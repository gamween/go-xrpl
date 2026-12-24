package invariants

import (
	"fmt"
	"slices"

	"github.com/LeJamon/go-xrpl/amendment"
	"github.com/LeJamon/go-xrpl/internal/tx"
	"github.com/LeJamon/go-xrpl/internal/tx/mptutil"
	"github.com/LeJamon/go-xrpl/internal/tx/vault"
	"github.com/LeJamon/go-xrpl/keylet"
	"github.com/LeJamon/go-xrpl/ledger/entry"
	"github.com/LeJamon/go-xrpl/protocol"
)

// loanReferenceChanges collects the ReferenceCount changes of a transaction and
// the loans that have to account for them.
type loanReferenceChanges struct {
	increased, decreased [][32]byte
	created, ended       []decodedLendingEntry
	setOnCreate          bool
	movedByMoreThanOne   bool
	deletedWithCount     bool
}

// checkMPTIssuanceReferenceCount verifies that a ReferenceCount moves only when a
// loan that it counts is created, paid off or defaulted.
func checkMPTIssuanceReferenceCount(transaction Transaction, entries []InvariantEntry, view ReadView, rules *amendment.Rules) *InvariantViolation {
	if rules == nil || !rules.Enabled(amendment.FeatureFixLendingProtocolV1_2) {
		return nil
	}

	var changes loanReferenceChanges
	for _, e := range entries {
		var err error
		switch e.EntryType {
		case entry.TypeMPTokenIssuance:
			err = changes.visitIssuance(e)
		case entry.TypeLoan:
			err = changes.visitLoan(e)
		}
		if err != nil {
			return referenceCountViolation(fmt.Sprintf("could not decode %s: %v", e.EntryType, err))
		}
	}

	switch {
	case changes.setOnCreate:
		return referenceCountViolation("new MPTokenIssuance has a ReferenceCount")
	case changes.movedByMoreThanOne:
		return referenceCountViolation("MPTokenIssuance ReferenceCount changed by more than one")
	case changes.deletedWithCount:
		return referenceCountViolation("MPTokenIssuance deleted with a non-zero ReferenceCount")
	}

	var maxIncreased, maxDecreased int
	switch transaction.TxType() {
	case protocol.TxTypeLoanSet:
		maxIncreased = 1
	case protocol.TxTypeLoanPay, protocol.TxTypeLoanManage:
		maxDecreased = 1
	}
	if len(changes.increased) > maxIncreased {
		return referenceCountViolation("ReferenceCount increased by something other than a single LoanSet")
	}
	if len(changes.decreased) > maxDecreased {
		return referenceCountViolation("ReferenceCount decreased by something other than a single LoanPay or LoanManage")
	}

	created, violation := countedIssuances(view, rules, changes.created)
	if violation != nil {
		return violation
	}
	if !slices.Equal(created, changes.increased) {
		return referenceCountViolation("ReferenceCount increases do not match the MPT Loans created")
	}
	ended, violation := countedIssuances(view, rules, changes.ended)
	if violation != nil {
		return violation
	}
	if !slices.Equal(ended, changes.decreased) {
		return referenceCountViolation("ReferenceCount decreases do not match the MPT Loans paid off or defaulted")
	}
	return nil
}

func (c *loanReferenceChanges) visitIssuance(e InvariantEntry) error {
	var before uint64
	if e.Before != nil {
		issuance, err := e.mpTokenIssuance(e.Before)
		if err != nil {
			return err
		}
		before = issuance.ReferenceCount
	}
	issuance, err := e.mpTokenIssuance(e.finalImage())
	if err != nil {
		return err
	}
	after := issuance.ReferenceCount

	switch {
	case e.IsDelete:
		c.deletedWithCount = c.deletedWithCount || before != 0 || after != 0
	case e.Before == nil:
		c.setOnCreate = c.setOnCreate || after != 0
	case before == after:
	case before < after && after-before == 1:
		c.increased = append(c.increased, e.Key)
	case after < before && before-after == 1:
		c.decreased = append(c.decreased, e.Key)
	default:
		c.movedByMoreThanOne = true
	}
	return nil
}

func (c *loanReferenceChanges) visitLoan(e InvariantEntry) error {
	if e.IsDelete {
		return nil
	}
	after, err := e.model(e.After)
	if err != nil {
		return err
	}
	if e.Before == nil {
		c.created = append(c.created, after)
		return nil
	}
	before, err := e.model(e.Before)
	if err != nil {
		return err
	}
	if u32Field(before, "PaymentRemaining") != 0 && u32Field(after, "PaymentRemaining") == 0 {
		c.ended = append(c.ended, after)
	}
	return nil
}

// countedIssuances returns the key of the issuance of every loan that is counted.
func countedIssuances(view ReadView, rules *amendment.Rules, loans []decodedLendingEntry) ([][32]byte, *InvariantViolation) {
	var keys [][32]byte
	for _, loan := range loans {
		data, found, violation := loanVaultForSchedule(view, loan)
		if violation != nil {
			return nil, violation
		}
		if !found {
			continue
		}
		var model entry.Vault
		if err := model.Decode(data); err != nil {
			return nil, referenceCountViolation(fmt.Sprintf("could not decode Vault: %v", err))
		}
		version, err := model.GetLEVersion()
		if err != nil {
			return nil, referenceCountViolation(fmt.Sprintf("could not decode Vault: %v", err))
		}
		asset, err := model.GetAsset()
		if err != nil {
			return nil, referenceCountViolation(fmt.Sprintf("could not decode Vault: %v", err))
		}
		if !vault.CountsLoans(rules, version, tx.Asset{MPTIssuanceID: asset.MPTIssuanceID}) {
			continue
		}
		id, err := mptutil.DecodeID(asset.MPTIssuanceID)
		if err != nil {
			return nil, referenceCountViolation(fmt.Sprintf("could not decode Vault: %v", err))
		}
		keys = append(keys, keylet.MPTIssuance(id).Key)
	}
	return keys, nil
}

func referenceCountViolation(message string) *InvariantViolation {
	return &InvariantViolation{Name: "ValidMPTIssuanceReferenceCount", Message: message}
}

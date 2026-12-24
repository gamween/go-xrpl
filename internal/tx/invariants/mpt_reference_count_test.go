package invariants

import (
	"encoding/hex"
	"strings"
	"testing"

	"github.com/LeJamon/go-xrpl/amendment"
	"github.com/LeJamon/go-xrpl/internal/ledger/state"
	vaulttx "github.com/LeJamon/go-xrpl/internal/tx/vault"
	"github.com/LeJamon/go-xrpl/keylet"
	"github.com/LeJamon/go-xrpl/ledger/entry"
	"github.com/LeJamon/go-xrpl/protocol"
)

type lentMPT struct {
	sequence uint32
	digit    string
}

func (m lentMPT) brokerID() string { return strings.Repeat(m.digit+"a", 32) }
func (m lentMPT) vaultID() string  { return strings.Repeat(m.digit+"b", 32) }

func mustDecodeKey(t *testing.T, value string) [32]byte {
	t.Helper()
	raw, err := hex.DecodeString(value)
	if err != nil {
		t.Fatalf("hex.DecodeString(%q): %v", value, err)
	}
	return [32]byte(raw)
}

func (m lentMPT) issuanceID(t *testing.T) [24]byte {
	t.Helper()
	return keylet.MakeMPTID(m.sequence, mustDecodeTestAccount(t, addrIssuer))
}

func (m lentMPT) issuance(t *testing.T, count uint64) []byte {
	t.Helper()
	data, err := state.SerializeMPTokenIssuance(&state.MPTokenIssuanceData{
		Issuer: mustDecodeTestAccount(t, addrIssuer), Sequence: m.sequence, ReferenceCount: count,
	})
	if err != nil {
		t.Fatalf("SerializeMPTokenIssuance: %v", err)
	}
	return data
}

func (m lentMPT) moveCount(t *testing.T, before, after uint64) InvariantEntry {
	t.Helper()
	return InvariantEntry{
		Key: keylet.MPTIssuance(m.issuanceID(t)).Key, EntryType: entry.TypeMPTokenIssuance,
		Before: m.issuance(t, before), After: m.issuance(t, after),
	}
}

func (m lentMPT) destroy(t *testing.T, before, final uint64) InvariantEntry {
	t.Helper()
	e := m.moveCount(t, before, final)
	e.DeleteFinal, e.After, e.IsDelete = e.After, nil, true
	return e
}

func (m lentMPT) loan(t *testing.T, paymentRemaining uint32) []byte {
	t.Helper()
	fields := loanInvariantMap(0, paymentRemaining)
	fields["LoanBrokerID"] = m.brokerID()
	return mustEncode(t, fields)
}

func (m lentMPT) createLoan(t *testing.T) InvariantEntry {
	t.Helper()
	return InvariantEntry{EntryType: entry.TypeLoan, After: m.loan(t, 1)}
}

func (m lentMPT) endLoan(t *testing.T) InvariantEntry {
	t.Helper()
	return InvariantEntry{EntryType: entry.TypeLoan, Before: m.loan(t, 1), After: m.loan(t, 0)}
}

func (m lentMPT) addBroker(t *testing.T, view mapView, version uint8, asset map[string]any) {
	t.Helper()
	broker := loanBrokerInvariantMap(1, "0")
	broker["VaultID"] = m.vaultID()
	view.data[keylet.LoanBrokerByID(mustDecodeKey(t, m.brokerID())).Key] = mustEncode(t, broker)
	vault := loanScheduleVaultMap(nil)
	vault["Asset"], vault["LEVersion"] = asset, version
	view.data[keylet.VaultByID(mustDecodeKey(t, m.vaultID())).Key] = mustEncode(t, vault)
}

func TestMPTIssuanceReferenceCount(t *testing.T) {
	first := lentMPT{sequence: 1, digit: "1"}
	second := lentMPT{sequence: 2, digit: "2"}
	secondCash := lentMPT{sequence: 2, digit: "3"}
	xrp := lentMPT{digit: "4"}
	orphan := lentMPT{digit: "5"}

	view := mapView{data: make(map[[32]byte][]byte)}
	for mpt, version := range map[lentMPT]uint8{
		first:      vaulttx.VaultVersionFixedPrecision,
		second:     vaulttx.VaultVersionFixedPrecision,
		secondCash: vaulttx.VaultVersionCashBasis,
	} {
		id := mpt.issuanceID(t)
		mpt.addBroker(t, view, version, map[string]any{"mpt_issuance_id": strings.ToUpper(hex.EncodeToString(id[:]))})
	}
	xrp.addBroker(t, view, vaulttx.VaultVersionFixedPrecision, map[string]any{"currency": "XRP"})

	created := first.moveCount(t, 0, 1)
	created.Before = nil

	const (
		loanSet    = protocol.TxTypeLoanSet
		loanPay    = protocol.TxTypeLoanPay
		loanManage = protocol.TxTypeLoanManage
		loanDelete = protocol.TxTypeLoanDelete
		accountSet = protocol.TxTypeAccountSet
		destroy    = protocol.TxTypeMPTokenIssuanceDestroy

		setOnCreate       = "new MPTokenIssuance has a ReferenceCount"
		movedByMore       = "MPTokenIssuance ReferenceCount changed by more than one"
		deletedWithCount  = "MPTokenIssuance deleted with a non-zero ReferenceCount"
		increasedByOther  = "ReferenceCount increased by something other than a single LoanSet"
		decreasedByOther  = "ReferenceCount decreased by something other than a single LoanPay or LoanManage"
		increasesMismatch = "ReferenceCount increases do not match the MPT Loans created"
		decreasesMismatch = "ReferenceCount decreases do not match the MPT Loans paid off or defaulted"
	)
	tests := []struct {
		name    string
		txType  TxType
		entries []InvariantEntry
		want    string
	}{
		{"loan created and counted", loanSet, []InvariantEntry{first.createLoan(t), first.moveCount(t, 2, 3)}, ""},
		{"loan paid off and released", loanPay, []InvariantEntry{first.endLoan(t), first.moveCount(t, 1, 0)}, ""},
		{"loan defaulted and released", loanManage, []InvariantEntry{first.endLoan(t), first.moveCount(t, 2, 1)}, ""},
		{"issuance destroyed without a count", destroy, []InvariantEntry{first.destroy(t, 0, 0)}, ""},
		{"cash basis loan created", loanSet, []InvariantEntry{secondCash.createLoan(t)}, ""},
		{"cash basis loan paid off", loanPay, []InvariantEntry{secondCash.endLoan(t), second.moveCount(t, 1, 1)}, ""},
		{"XRP loan created", loanSet, []InvariantEntry{xrp.createLoan(t)}, ""},
		{"loan without a broker created", loanSet, []InvariantEntry{orphan.createLoan(t)}, ""},

		{"issuance created with a count", protocol.TxTypeMPTokenIssuanceCreate, []InvariantEntry{created}, setOnCreate},
		{"count raised by two", loanSet, []InvariantEntry{first.moveCount(t, 2, 4)}, movedByMore},
		{"count lowered by two", loanPay, []InvariantEntry{first.moveCount(t, 2, 0)}, movedByMore},
		{"counted issuance deleted", destroy, []InvariantEntry{first.destroy(t, 2, 2)}, deletedWithCount},
		{"count cleared before the delete", destroy, []InvariantEntry{first.destroy(t, 2, 0)}, deletedWithCount},
		{"count raised before the delete", destroy, []InvariantEntry{first.destroy(t, 0, 1)}, deletedWithCount},
		{"count raised by another transaction", accountSet, []InvariantEntry{first.moveCount(t, 2, 3)}, increasedByOther},
		{"count lowered by another transaction", accountSet, []InvariantEntry{first.moveCount(t, 2, 1)}, decreasedByOther},
		{"count lowered by LoanDelete", loanDelete, []InvariantEntry{first.moveCount(t, 2, 1)}, decreasedByOther},
		{"loan created by LoanPay", loanPay, []InvariantEntry{first.createLoan(t), first.moveCount(t, 2, 3)}, increasedByOther},
		{"loan ended by LoanSet", loanSet, []InvariantEntry{first.endLoan(t), first.moveCount(t, 2, 1)}, decreasedByOther},
		{"two issuances raised", loanSet, []InvariantEntry{
			first.createLoan(t), first.moveCount(t, 2, 3), second.createLoan(t), second.moveCount(t, 1, 2),
		}, increasedByOther},
		{"two issuances lowered", loanPay, []InvariantEntry{
			first.endLoan(t), first.moveCount(t, 2, 1), second.endLoan(t), second.moveCount(t, 1, 0),
		}, decreasedByOther},
		{"count raised without a loan", loanSet, []InvariantEntry{first.moveCount(t, 2, 3)}, increasesMismatch},
		{"count lowered without a loan", loanPay, []InvariantEntry{first.moveCount(t, 2, 1)}, decreasesMismatch},
		{"loan created without a count", loanSet, []InvariantEntry{first.createLoan(t)}, increasesMismatch},
		{"loan paid off without a release", loanPay, []InvariantEntry{first.endLoan(t)}, decreasesMismatch},
		{"loan defaulted without a release", loanManage, []InvariantEntry{first.endLoan(t)}, decreasesMismatch},
		{"loan created on another issuance", loanSet, []InvariantEntry{first.createLoan(t), second.moveCount(t, 1, 2)}, increasesMismatch},
		{"loan ended on another issuance", loanPay, []InvariantEntry{first.endLoan(t), second.moveCount(t, 1, 0)}, decreasesMismatch},
		{"cash basis loan counted", loanSet, []InvariantEntry{secondCash.createLoan(t), second.moveCount(t, 1, 2)}, increasesMismatch},
		{"cash basis loan paid off and released", loanPay, []InvariantEntry{secondCash.endLoan(t), second.moveCount(t, 1, 0)}, decreasesMismatch},
		{"cash basis loan defaulted and released", loanManage, []InvariantEntry{secondCash.endLoan(t), second.moveCount(t, 1, 0)}, decreasesMismatch},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tx := vvTx{txType: tc.txType}
			enabled := amendment.NewRules([][32]byte{amendment.FeatureFixLendingProtocolV1_2})
			var got string
			if v := checkMPTIssuanceReferenceCount(tx, tc.entries, view, enabled); v != nil {
				got = v.Message
			}
			if got != tc.want {
				t.Errorf("violation = %q, want %q", got, tc.want)
			}
			if v := checkMPTIssuanceReferenceCount(tx, tc.entries, view, amendment.NewRules(nil)); v != nil {
				t.Errorf("violation without the amendment = %v, want none", v)
			}
		})
	}
}

func TestCheckInvariantsCoversMPTIssuanceReferenceCount(t *testing.T) {
	mpt := lentMPT{sequence: 1}
	entries := []InvariantEntry{mpt.moveCount(t, 0, 1)}
	tx := stubTx{txType: protocol.TxTypeAccountSet}

	rules := amendment.NewRules([][32]byte{amendment.FeatureFixLendingProtocolV1_2})
	violation := CheckInvariants(tx, TesSUCCESS, 0, 0, entries, stubView{}, rules)
	if violation == nil || violation.Name != "ValidMPTIssuanceReferenceCount" {
		t.Errorf("violation = %v, want ValidMPTIssuanceReferenceCount", violation)
	}
	if violation := CheckInvariants(tx, TesSUCCESS, 0, 0, entries, stubView{}, amendment.NewRules(nil)); violation != nil {
		t.Errorf("violation without the amendment = %v, want none", violation)
	}
}

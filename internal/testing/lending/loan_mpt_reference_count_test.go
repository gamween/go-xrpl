package lending_test

import (
	"encoding/hex"
	"fmt"
	"strings"
	"testing"

	jtx "github.com/LeJamon/go-xrpl/internal/testing"
	batchtest "github.com/LeJamon/go-xrpl/internal/testing/batch"
	"github.com/LeJamon/go-xrpl/internal/tx"
	batchtx "github.com/LeJamon/go-xrpl/internal/tx/batch"
	"github.com/LeJamon/go-xrpl/internal/tx/lending"
	mpttx "github.com/LeJamon/go-xrpl/internal/tx/mpt"
	"github.com/LeJamon/go-xrpl/internal/tx/vault"
	"github.com/LeJamon/go-xrpl/keylet"
	"github.com/stretchr/testify/require"
)

type mptLoanFixture struct{ *vaultLoanFixture }

func newMPTLoanFixture(t *testing.T, version uint8, withoutFix bool) mptLoanFixture {
	t.Helper()
	return mptLoanFixture{newVaultBrokerFixture(t, vaultLoanScenario{
		version: version, kind: "MPT", deposits: []int64{1_000}, withoutFix: withoutFix,
	})}
}

func (f mptLoanFixture) secondVault() mptLoanFixture {
	f.t.Helper()
	second := *f.vaultLoanFixture
	second.openVault(vaultLoanScenario{version: vault.VaultVersionFixedPrecision, deposits: []int64{1_000}})
	return mptLoanFixture{&second}
}

func (f mptLoanFixture) issuanceKey() keylet.Keylet {
	f.t.Helper()
	id, err := hex.DecodeString(f.asset.MPTIssuanceID)
	require.NoError(f.t, err)
	return keylet.MPTIssuance([24]byte(id))
}

func (f mptLoanFixture) requireCount(want any) {
	f.t.Helper()
	assertLendingField(f.t, "MPTokenIssuance", decodeLendingEntry(f.t, f.env, f.issuanceKey()), "ReferenceCount", want)
}

func (f mptLoanFixture) requireLoanEnded() {
	f.t.Helper()
	assertLendingField(f.t, "Loan", decodeLendingEntry(f.t, f.env, f.loanKey), "PaymentRemaining", nil)
}

func (f mptLoanFixture) endLoan(defaulted bool) {
	f.t.Helper()
	if defaulted {
		f.defaultLoan()
	} else {
		f.payLoan(f.amount(1_000, 0), 0)
	}
	f.requireLoanEnded()
}

func paymentTerms(payments, interval uint32) func(*lending.LoanSet) {
	return func(loan *lending.LoanSet) {
		loan.PaymentTotal, loan.PaymentInterval = &payments, &interval
	}
}

func loanEnding(defaulted bool) string {
	if defaulted {
		return "defaulted"
	}
	return "paid off"
}

func TestLoanSetCountsEachMPTLoan(t *testing.T) {
	f := newMPTLoanFixture(t, vault.VaultVersionFixedPrecision, false)
	for i := 1; i <= 10; i++ {
		result := f.openLoan(f.borrower, 100, nil)
		want := fmt.Sprintf("%x", i)
		f.requireCount(want)

		key := f.issuanceKey()
		index := strings.ToUpper(hex.EncodeToString(key.Key[:]))
		var node *tx.AffectedNode
		for j, candidate := range result.Metadata.AffectedNodes {
			if candidate.LedgerIndex == index {
				node = &result.Metadata.AffectedNodes[j]
			}
		}
		require.NotNil(t, node, "LoanSet metadata has no node for the issuance")
		require.Equal(t, "ModifiedNode", node.NodeType)
		require.Equal(t, want, node.FinalFields()["ReferenceCount"])
	}
}

func TestLoanSetCountsMPTLoanOfAnyBorrower(t *testing.T) {
	f := newMPTLoanFixture(t, vault.VaultVersionFixedPrecision, false)
	f.openLoan(f.issuer, 500, nil)
	f.requireCount("1")
	f.openLoan(f.owner, 500, nil)
	f.requireCount("2")
}

func TestLoanSetCountsMPTLoansInBatch(t *testing.T) {
	f := newMPTLoanFixture(t, vault.VaultVersionFixedPrecision, false)
	setVaultLoanRules(f.env, map[string]bool{"LendingProtocolV1_3": true, "BatchV1_1": true})

	sequence := f.env.Seq(f.borrower)
	fee := batchtest.CalcBatchFeeFromEnv(f.env, 1, 2)
	builder := batchtest.NewBatchBuilder(f.borrower, sequence, fee, batchtx.BatchFlagAllOrNothing).AddSigner(f.owner)
	for i := uint32(1); i <= 2; i++ {
		loan := lending.NewLoanSet(f.borrower.Address, f.brokerID, "500")
		loan.Counterparty = f.owner.Address
		inner := sequence + i
		loan.Fee, loan.Sequence = "0", &inner
		loan.SetFlags(tx.TfInnerBatchTxn)
		builder.AddInnerTx(loan)
	}
	jtx.RequireTxSuccess(t, f.env.Submit(builder.MustBuild()))
	f.env.Close()

	f.requireCount("2")
}

func TestLoanPayReleasesMPTLoanWithItsLastPayment(t *testing.T) {
	t.Run("scheduled payments", func(t *testing.T) {
		f := newMPTLoanFixture(t, vault.VaultVersionFixedPrecision, false)
		f.openLoan(f.borrower, 1_000, paymentTerms(2, 120))

		f.payLoan(f.amount(500, 0), 0)
		assertLendingField(t, "Loan", decodeLendingEntry(t, f.env, f.loanKey), "PaymentRemaining", uint32(1))
		f.requireCount("1")

		f.payLoan(f.amount(500, 0), 0)
		f.requireLoanEnded()
		f.requireCount(nil)
	})

	t.Run("full early payment", func(t *testing.T) {
		f := newMPTLoanFixture(t, vault.VaultVersionFixedPrecision, false)
		f.openLoan(f.borrower, 1_000, paymentTerms(3, 120))

		f.payLoan(f.amount(1_000, 0), lending.TfLoanFullPayment)
		f.requireLoanEnded()
		f.requireCount(nil)
	})

	t.Run("issuer pays its own loan", func(t *testing.T) {
		f := newMPTLoanFixture(t, vault.VaultVersionFixedPrecision, false)
		f.openLoan(f.issuer, 1_000, nil)
		assertLendingField(t, "MPTokenIssuance", decodeLendingEntry(t, f.env, f.issuanceKey()), "OutstandingAmount", "0")

		pay := lending.NewLoanPay(f.issuer.Address, f.loanID(), f.amount(1_000, 0))
		jtx.RequireTxSuccess(t, f.env.Submit(pay))
		f.requireLoanEnded()
		assertLendingField(t, "MPTokenIssuance", decodeLendingEntry(t, f.env, f.issuanceKey()), "OutstandingAmount", "1000")
		f.requireCount(nil)
	})
}

func TestLoanManageReleasesMPTLoanOnlyOnDefault(t *testing.T) {
	t.Run("impaired then defaulted", func(t *testing.T) {
		f := newMPTLoanFixture(t, vault.VaultVersionFixedPrecision, false)
		f.openLoan(f.borrower, 1_000, nil)
		f.impairLoan()
		f.requireCount("1")
		f.defaultImpairedLoan()
		f.requireLoanEnded()
		f.requireCount(nil)
	})

	t.Run("locked issuance", func(t *testing.T) {
		f := newMPTLoanFixture(t, vault.VaultVersionFixedPrecision, false)
		f.openLoan(f.borrower, 1_000, nil)
		lock := mpttx.NewMPTokenIssuanceSet(f.issuer.Address, f.asset.MPTIssuanceID)
		lock.SetFlags(mpttx.MPTokenIssuanceSetFlagLock)
		jtx.RequireTxSuccess(t, f.env.Submit(lock))
		f.requireCount("1")
		f.defaultLoan()
		f.requireCount(nil)
	})
}

func TestMPTLoansOfTwoVaultsShareOneCount(t *testing.T) {
	first := newMPTLoanFixture(t, vault.VaultVersionFixedPrecision, false)
	first.openLoan(first.borrower, 1_000, paymentTerms(1, 10_000))
	second := first.secondVault()
	second.openLoan(second.borrower, 1_000, nil)
	first.requireCount("2")

	first.payLoan(first.amount(1_000, 0), 0)
	first.requireCount("1")
	first.deleteLoan()
	first.requireCount("1")

	second.payLoan(second.amount(1_000, 0), 0)
	first.requireCount(nil)

	first.openLoan(first.borrower, 500, nil)
	first.requireCount("1")
}

func TestMPTLoanIsNotCounted(t *testing.T) {
	tests := []struct {
		name       string
		version    uint8
		withoutFix bool
	}{
		{"vault without a version", 0, false},
		{"cash basis vault", vault.VaultVersionCashBasis, false},
		{"fixed precision vault without the amendment", vault.VaultVersionFixedPrecision, true},
	}
	for _, tc := range tests {
		for _, defaulted := range []bool{false, true} {
			t.Run(tc.name+" "+loanEnding(defaulted), func(t *testing.T) {
				f := newMPTLoanFixture(t, tc.version, tc.withoutFix)
				f.openLoan(f.borrower, 1_000, nil)
				f.requireCount(nil)
				f.endLoan(defaulted)
				f.requireCount(nil)
			})
		}
	}
}

func TestMPTLoanCreatedBeforeTheAmendmentReleasesNothing(t *testing.T) {
	for _, defaulted := range []bool{false, true} {
		t.Run(loanEnding(defaulted), func(t *testing.T) {
			f := newMPTLoanFixture(t, vault.VaultVersionCashBasis, true)
			f.openLoan(f.borrower, 1_000, nil)
			setVaultLoanRules(f.env, map[string]bool{"fixLendingProtocolV1_2": true})
			f.requireCount(nil)

			f.endLoan(defaulted)
			f.requireCount(nil)
			f.deleteLoan()
			jtx.RequireTxSuccess(t, f.env.Submit(lending.NewLoanBrokerDelete(f.owner.Address, f.brokerID)))
		})

		t.Run(loanEnding(defaulted)+" next to a counted loan", func(t *testing.T) {
			older := newMPTLoanFixture(t, vault.VaultVersionCashBasis, true)
			older.openLoan(older.borrower, 1_000, paymentTerms(1, 10_000))
			setVaultLoanRules(older.env, map[string]bool{"fixLendingProtocolV1_2": true})
			counted := older.secondVault()
			counted.openLoan(counted.borrower, 1_000, paymentTerms(1, 20_000))
			counted.requireCount("1")

			older.endLoan(defaulted)
			counted.requireCount("1")
			counted.endLoan(defaulted)
			counted.requireCount(nil)
		})
	}
}

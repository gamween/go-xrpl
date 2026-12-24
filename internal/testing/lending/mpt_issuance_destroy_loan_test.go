package lending_test

import (
	"testing"

	jtx "github.com/LeJamon/go-xrpl/internal/testing"
	"github.com/LeJamon/go-xrpl/internal/tx/clawback"
	"github.com/LeJamon/go-xrpl/internal/tx/lending"
	mpttx "github.com/LeJamon/go-xrpl/internal/tx/mpt"
	"github.com/LeJamon/go-xrpl/internal/tx/payment"
	"github.com/LeJamon/go-xrpl/internal/tx/vault"
	"github.com/stretchr/testify/require"
)

func (f mptLoanFixture) destroyIssuance() jtx.TxResult {
	f.t.Helper()
	assertLendingField(f.t, "MPTokenIssuance", decodeLendingEntry(f.t, f.env, f.issuanceKey()), "OutstandingAmount", "0")
	return f.env.Submit(mpttx.NewMPTokenIssuanceDestroy(f.issuer.Address, f.asset.MPTIssuanceID))
}

func (f mptLoanFixture) requireDestroyRefused() {
	f.t.Helper()
	jtx.RequireTxClaimed(f.t, f.destroyIssuance(), jtx.TecHAS_OBLIGATIONS)
	f.requireCount("1")
}

func (f mptLoanFixture) requireDestroyed() {
	f.t.Helper()
	jtx.RequireTxSuccess(f.t, f.destroyIssuance())
	jtx.RequireLedgerEntryNotExists(f.t, f.env, f.issuanceKey())
}

func (f mptLoanFixture) sendToIssuer(from *jtx.Account, value int64) {
	f.t.Helper()
	jtx.RequireTxSuccess(f.t, f.env.Submit(payment.NewPayment(from.Address, f.issuer.Address, f.amount(value, 0))))
}

func TestMPTIssuanceDestroyWaitsForTheLoanToEnd(t *testing.T) {
	tests := []struct {
		name   string
		borrow func(f mptLoanFixture)
	}{
		{"borrower returned the tokens", func(f mptLoanFixture) {
			f.openLoan(f.borrower, 1_000, nil)
			f.sendToIssuer(f.borrower, 1_000)
		}},
		{"issuer is the borrower", func(f mptLoanFixture) {
			f.openLoan(f.issuer, 1_000, nil)
		}},
		{"broker owner is the borrower", func(f mptLoanFixture) {
			f.openLoan(f.owner, 1_000, nil)
			f.sendToIssuer(f.owner, 1_000)
		}},
		{"issuer clawed the tokens back", func(f mptLoanFixture) {
			f.openLoan(f.borrower, 1_000, nil)
			claw := clawback.NewMPTokenClawback(f.issuer.Address, f.borrower.Address, f.amount(1_000, 0))
			jtx.RequireTxSuccess(f.t, f.env.Submit(claw))
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newMPTLoanFixture(t, vault.VaultVersionFixedPrecision, false)
			tc.borrow(f)
			f.requireDestroyRefused()
			f.impairLoan()
			f.requireDestroyRefused()
			f.defaultImpairedLoan()
			f.requireDestroyed()
		})
	}
}

func TestMPTIssuerCannotEndTheLoan(t *testing.T) {
	f := newMPTLoanFixture(t, vault.VaultVersionFixedPrecision, false)
	f.openLoan(f.borrower, 1_000, nil)
	f.sendToIssuer(f.borrower, 1_000)
	f.closePastDue(vaultLoanGrace + 1)

	manage := lending.NewLoanManage(f.issuer.Address, f.loanID())
	manage.SetFlags(lending.TfLoanDefault)
	jtx.RequireTxClaimed(t, f.env.Submit(manage), jtx.TecNO_PERMISSION)
	jtx.RequireTxClaimed(t, f.env.Submit(lending.NewLoanDelete(f.issuer.Address, f.loanID())), jtx.TecHAS_OBLIGATIONS)
	f.requireDestroyRefused()

	f.manageLoan(lending.TfLoanDefault)
	f.requireDestroyed()
}

func TestMPTIssuanceDestroyWithEndedLoan(t *testing.T) {
	versions := []struct {
		name    string
		version uint8
	}{
		{"fixed precision", vault.VaultVersionFixedPrecision},
		{"cash basis", vault.VaultVersionCashBasis},
	}
	for _, tc := range versions {
		t.Run(tc.name+" paid off", func(t *testing.T) {
			f := newMPTLoanFixture(t, tc.version, false)
			f.openLoan(f.borrower, 1_000, nil)
			f.endLoan(false)
			f.reachRedemption()
			holder := f.holders[0]
			withdraw := vault.NewVaultWithdraw(holder.Address, f.vaultID, f.amount(1_000, 0))
			jtx.RequireTxSuccess(t, f.env.Submit(withdraw))
			f.sendToIssuer(holder, 1_000)

			f.requireDestroyed()
			f.deleteLoan()
			f.deleteEmptyVault()
		})

		t.Run(tc.name+" defaulted", func(t *testing.T) {
			f := newMPTLoanFixture(t, tc.version, false)
			f.openLoan(f.borrower, 1_000, nil)
			f.sendToIssuer(f.borrower, 1_000)
			f.endLoan(true)

			f.requireDestroyed()
			f.deleteLoan()
			jtx.RequireTxSuccess(t, f.env.Submit(lending.NewLoanBrokerDelete(f.owner.Address, f.brokerID)))
			burn := vault.NewVaultClawback(f.owner.Address, f.vaultID, f.holders[0].Address)
			jtx.RequireTxSuccess(t, f.env.Submit(burn))
			jtx.RequireTxSuccess(t, f.env.Submit(vault.NewVaultDelete(f.owner.Address, f.vaultID)))
			require.False(t, f.env.LedgerEntryExists(f.vaultKey))
		})
	}
}

func TestMPTIssuanceDestroyIgnoresUncountedLoan(t *testing.T) {
	tests := []struct {
		name       string
		version    uint8
		withoutFix bool
		enableFix  bool
	}{
		{"cash basis vault", vault.VaultVersionCashBasis, false, false},
		{"cash basis vault without the amendment", vault.VaultVersionCashBasis, true, false},
		{"fixed precision vault without the amendment", vault.VaultVersionFixedPrecision, true, false},
		{"loan created before the amendment", vault.VaultVersionCashBasis, true, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newMPTLoanFixture(t, tc.version, tc.withoutFix)
			f.openLoan(f.borrower, 1_000, nil)
			f.sendToIssuer(f.borrower, 1_000)
			if tc.enableFix {
				setVaultLoanRules(f.env, map[string]bool{"fixLendingProtocolV1_2": true})
			}

			f.requireDestroyed()
			f.endLoan(true)
			f.deleteLoan()
		})
	}
}

func TestMPTIssuanceDestroyIgnoresTheCountWithoutTheAmendment(t *testing.T) {
	f := newMPTLoanFixture(t, vault.VaultVersionFixedPrecision, false)
	f.openLoan(f.borrower, 1_000, nil)
	f.sendToIssuer(f.borrower, 1_000)
	f.requireCount("1")

	setVaultLoanRules(f.env, map[string]bool{"fixLendingProtocolV1_2": false})
	f.requireDestroyed()
}

func TestMPTIssuanceDestroyWithOlderLoanNextToCountedLoan(t *testing.T) {
	older := newMPTLoanFixture(t, vault.VaultVersionCashBasis, true)
	older.openLoan(older.borrower, 1_000, paymentTerms(1, 10_000))
	setVaultLoanRules(older.env, map[string]bool{"fixLendingProtocolV1_2": true})
	counted := older.secondVault()
	counted.openLoan(counted.borrower, 1_000, paymentTerms(1, 20_000))
	counted.sendToIssuer(counted.borrower, 2_000)

	older.endLoan(true)
	counted.requireDestroyRefused()
	counted.endLoan(true)
	counted.requireDestroyed()
}

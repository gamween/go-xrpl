package lending_test

import (
	"testing"

	"github.com/LeJamon/go-xrpl/internal/ledger/state"
	jtx "github.com/LeJamon/go-xrpl/internal/testing"
	"github.com/LeJamon/go-xrpl/internal/tx"
	"github.com/LeJamon/go-xrpl/internal/tx/lending"
	"github.com/LeJamon/go-xrpl/internal/tx/ter"
	"github.com/LeJamon/go-xrpl/internal/tx/vault"
	"github.com/LeJamon/go-xrpl/keylet"
	"github.com/stretchr/testify/require"
)

func (f *vaultLoanFixture) newIOUBorrower(name string, trust, funds int64) *jtx.Account {
	f.t.Helper()
	account := jtx.NewAccount(name)
	f.env.FundAmount(account, 10_000_000_000)
	f.env.Trust(account, f.amount(trust, 0))
	f.fund(account, funds)
	return account
}

func (f *vaultLoanFixture) submitLoanPay(amount tx.Amount, flags uint32) jtx.TxResult {
	f.t.Helper()
	pay := lending.NewLoanPay(f.borrower.Address, f.loanID(), amount)
	pay.SetFlags(flags)
	return f.env.Submit(pay)
}

type loanBalances struct {
	available, deployed, loss, borrower, owner state.XRPLNumber
}

func (f *vaultLoanFixture) loanBalances() loanBalances {
	f.t.Helper()
	fields := decodeLendingEntry(f.t, f.env, f.vaultKey)
	return loanBalances{
		available: matrixNumber(f.t, fields, "AssetsAvailable"),
		deployed:  matrixNumber(f.t, fields, "AssetsDeployed"),
		loss:      matrixNumber(f.t, fields, "LossUnrealized"),
		borrower:  f.balance(f.borrower),
		owner:     f.balance(f.owner),
	}
}

type loanBalanceChange struct {
	available, deployed, loss, borrower, owner string
}

func (b loanBalances) changeSince(before loanBalances) loanBalanceChange {
	return loanBalanceChange{
		available: b.available.Sub(before.available).String(),
		deployed:  b.deployed.Sub(before.deployed).String(),
		loss:      b.loss.Sub(before.loss).String(),
		borrower:  b.borrower.Sub(before.borrower).String(),
		owner:     b.owner.Sub(before.owner).String(),
	}
}

func TestLoanPayInstalmentBelowTheUnitOfACoarsenedVault(t *testing.T) {
	const interval, late = 1_000 * oneDay, lending.TfLoanLatePayment
	unchanged := loanBalanceChange{"0", "0", "0", "0", "0"}
	closedForFree := loanBalanceChange{"0", "-0.5", "0", "0", "0"}
	oneUnit := loanBalanceChange{"1", "-0.1", "0", "-1", "0"}
	for _, tc := range []struct {
		name       string
		pastDue    uint32
		lateRate   uint32
		withoutFix bool
		tenths     int64
		flags      uint32
		want       ter.Result
		change     loanBalanceChange
		remaining  uint32
	}{
		{"one on time", 0, 0, false, 1, 0, ter.TecPRECISION_LOSS, unchanged, 5},
		{"two on time", 0, 0, false, 2, 0, ter.TecPRECISION_LOSS, unchanged, 5},
		{"all on time", 0, 0, false, 5, 0, ter.TesSUCCESS, closedForFree, 0},
		{"full payment on time", 0, 0, false, 5, lending.TfLoanFullPayment, ter.TesSUCCESS, closedForFree, 0},
		{"regular payment once late", 1, 0, false, 5, 0, ter.TecEXPIRED, unchanged, 5},
		{"full payment once late", 1, 0, false, 5, lending.TfLoanFullPayment, ter.TecEXPIRED, unchanged, 5},
		{"late, less than one unit", 1, 0, false, 1, late, ter.TecINSUFFICIENT_PAYMENT, unchanged, 5},
		{"late, one unit", 1, 0, false, 10, late, ter.TesSUCCESS, oneUnit, 4},
		{"late with interest above one unit", 2 * oneYear, 100_000, false, 15, late, ter.TesSUCCESS, oneUnit, 4},
		{"late without the fix", 1, 0, true, 1, late, ter.TecPRECISION_LOSS, unchanged, 5},
		{"late, all instalments without the fix", 1, 0, true, 5, late, ter.TecPRECISION_LOSS, unchanged, 5},
		{"late, one unit without the fix", 1, 0, true, 10, late, ter.TecPRECISION_LOSS, unchanged, 5},
		{"late with interest above one unit without the fix", 2 * oneYear, 100_000, true, 15, late, ter.TesSUCCESS, oneUnit, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var borrower *jtx.Account
			f := newCoarsenedVault(t, tc.withoutFix, func(f *vaultLoanFixture) {
				borrower = f.newIOUBorrower("small", 1_000, 1)
				f.openLoan(borrower, 0, zeroInterestTerms("0.5", 5, interval, tc.lateRate))
			})
			f.borrower = borrower
			if tc.pastDue != 0 {
				f.closePastDue(tc.pastDue)
			}
			f.fund(borrower, 1)
			before := f.loanBalances()

			require.Equal(t, tc.want.String(), f.submitLoanPay(f.amount(tc.tenths, -1), tc.flags).Code)
			require.Equal(t, tc.change, f.loanBalances().changeSince(before))
			require.Equal(t, tc.remaining, f.loanLoss().remaining)
		})
	}
}

func newScaleZeroCoarsenedVault(t *testing.T, withoutFix bool) (f *vaultLoanFixture, small, withFee, onGrid keylet.Keylet) {
	t.Helper()
	const month, trust = 30 * oneDay, int64(100_000_000_000_000_000)
	scale, closeRate, lateFee := uint8(0), uint32(100_000), "3"
	f = newVaultBrokerFixture(t, vaultLoanScenario{
		version: vault.VaultVersionFixedPrecision, kind: "IOU", deposits: []int64{8_999_999_999_999_900},
		withoutFix: withoutFix, investment: oneYear, scale: &scale, trust: trust, managementFeeRate: 10_000,
	})
	f.fund(f.borrower, 20_000_000_000_000_000)
	borrower := f.newIOUBorrower("small", 1_000, 100)
	f.openLoan(f.borrower, 0, func(set *lending.LoanSet) {
		zeroInterestTerms("7999999999999999", 2, month, 0)(set)
		set.CloseInterestRate = &closeRate
	})
	large := f.loanKey
	open := func(principal string, fee *string) keylet.Keylet {
		f.openLoan(borrower, 0, func(set *lending.LoanSet) {
			zeroInterestTerms(principal, 2, 10*oneDay, 0)(set)
			set.LatePaymentFee = fee
		})
		return f.loanKey
	}
	small, withFee, onGrid = open("2", nil), open("2", &lateFee), open("30", nil)

	f.loanKey = large
	start := decodeLendingEntry(t, f.env, large)["StartDate"].(uint32)
	f.env.CloseToParentCloseTime(start + 5*oneDay)
	f.payLoan(f.amount(16_000_000_000_000_000, 0), lending.TfLoanFullPayment)
	f.borrower = borrower
	return f, small, withFee, onGrid
}

func TestLateInstalmentBelowTheGridPaysOneUnit(t *testing.T) {
	f, small, withFee, onGrid := newScaleZeroCoarsenedVault(t, false)
	pay := func(loan keylet.Keylet, amount int64, flags uint32, want ter.Result) {
		t.Helper()
		f.loanKey = loan
		require.Equal(t, want.String(), f.submitLoanPay(f.amount(amount, 0), flags).Code)
	}
	payLate := func(loan keylet.Keylet, amount int64, want loanBalanceChange, remaining uint32) {
		t.Helper()
		before := f.loanBalances()
		pay(loan, amount, lending.TfLoanLatePayment, ter.TesSUCCESS)
		require.Equal(t, want, f.loanBalances().changeSince(before))
		after := f.loanLoss()
		require.False(t, after.impaired)
		require.Equal(t, remaining, after.remaining)
	}
	pay(small, 1, 0, ter.TecPRECISION_LOSS)

	for _, round := range []struct {
		loss      string
		remaining uint32
	}{{"2", 1}, {"1", 0}} {
		f.loanKey = onGrid
		f.closePastDue(vaultLoanGrace + oneDay)
		f.loanKey = small
		f.manageLoan(lending.TfLoanImpair)
		pay(withFee, 4, lending.TfLoanLatePayment, ter.TecINSUFFICIENT_PAYMENT)
		pay(small, 1, lending.TfLoanLatePayment, ter.TecINSUFFICIENT_PAYMENT)
		require.Equal(t, loanLoss{true, round.remaining + 1, round.loss}, f.loanLoss())

		payLate(small, 10, loanBalanceChange{"10", "-1", "-" + round.loss, "-10", "0"}, round.remaining)
		payLate(withFee, 13, loanBalanceChange{"10", "-1", "0", "-13", "3"}, round.remaining)
		payLate(onGrid, 15, loanBalanceChange{"10", "-15", "0", "-10", "0"}, round.remaining)
	}
	require.Equal(t, "0", f.deployed())
	for _, loan := range []keylet.Keylet{small, withFee, onGrid} {
		f.loanKey = loan
		f.deleteLoan()
	}
}

func TestLateInstalmentBelowTheGridIsRejectedWithoutFix(t *testing.T) {
	f, small, withFee, onGrid := newScaleZeroCoarsenedVault(t, true)
	f.loanKey = onGrid
	f.closePastDue(vaultLoanGrace + oneDay)
	before := f.loanBalances()
	for _, tc := range []struct {
		loan   keylet.Keylet
		amount int64
	}{{small, 1}, {small, 20}, {withFee, 13}} {
		f.loanKey = tc.loan
		require.Equal(t, ter.TecPRECISION_LOSS.String(), f.submitLoanPay(f.amount(tc.amount, 0), lending.TfLoanLatePayment).Code)
		require.Equal(t, uint32(2), f.loanLoss().remaining)
	}
	require.Equal(t, loanBalanceChange{"0", "0", "0", "0", "0"}, f.loanBalances().changeSince(before))
}

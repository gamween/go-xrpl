package lending_test

import (
	"testing"

	"github.com/LeJamon/go-xrpl/internal/tx/lending"
	"github.com/LeJamon/go-xrpl/internal/tx/vault"
	"github.com/stretchr/testify/require"
)

const zeroValuePayments = 16

type loanAmounts struct {
	remaining                 uint32
	value, principal, feeOwed string
}

func (f *vaultLoanFixture) loanAmounts() loanAmounts {
	f.t.Helper()
	loan := decodeLendingEntry(f.t, f.env, f.loanKey)
	remaining, _ := loan["PaymentRemaining"].(uint32)
	return loanAmounts{
		remaining: remaining,
		value:     matrixNumber(f.t, loan, "TotalValueOutstanding").String(),
		principal: matrixNumber(f.t, loan, "PrincipalOutstanding").String(),
		feeOwed:   matrixNumber(f.t, loan, "ManagementFeeOutstanding").String(),
	}
}

func newLoanBelowOneUnitPerInstalment(t *testing.T, flags uint32) *vaultLoanFixture {
	t.Helper()
	f := newVaultLoanFixture(t, vaultLoanScenario{
		version: vault.VaultVersionFixedPrecision, kind: "IOU", deposits: []int64{1_000_000}, principal: 6,
		managementFeeRate: 10_000, scale: new(uint8), investment: 18 * oneYear,
		terms: func(set *lending.LoanSet) {
			zeroInterestTerms("6", zeroValuePayments, oneYear, 100_000)(set)
			rate := uint32(14_500)
			set.InterestRate = &rate
			set.SetFlags(flags)
		},
	})
	f.fund(f.borrower, 1_000)
	return f
}

func TestEveryInstalmentBelowOneUnitIsWorthOneUnit(t *testing.T) {
	f := newLoanBelowOneUnitPerInstalment(t, 0)
	for remaining := uint32(zeroValuePayments); remaining > 0; remaining-- {
		require.Equal(t, remaining, f.loanAmounts().remaining)
		value := matrixNumber(t, decodeLendingEntry(t, f.env, f.loanKey), "TotalValueOutstanding")
		if paid := zeroValuePayments - remaining; paid == 3 || paid == 4 {
			f.closePastDue(oneYear / 5)
			before := f.balance(f.borrower)
			f.payLoan(f.amount(3, 0), lending.TfLoanLatePayment)
			require.Equal(t, "3", before.Sub(f.balance(f.borrower)).String())
		} else {
			f.payLoan(f.amount(1, 0), 0)
		}
		left := matrixNumber(t, decodeLendingEntry(t, f.env, f.loanKey), "TotalValueOutstanding")
		require.Equal(t, "1", value.Sub(left).String())
		if remaining == 2 {
			require.Equal(t, loanAmounts{1, "1", "1", "0"}, f.loanAmounts())
		}
	}
	require.Equal(t, loanAmounts{0, "0", "0", "0"}, f.loanAmounts())
}

func TestInstalmentWithTwoLeftBelowOneUnit(t *testing.T) {
	for _, tc := range []struct {
		name      string
		loanFlags uint32
		pay       func(*vaultLoanFixture)
	}{
		{"with the final instalment", 0, func(f *vaultLoanFixture) {
			before := f.balance(f.borrower)
			f.payLoan(f.amount(2, 0), 0)
			require.Equal(f.t, "2", before.Sub(f.balance(f.borrower)).String())
		}},
		{"late", 0, func(f *vaultLoanFixture) {
			f.closePastDue(oneYear / 5)
			f.payLoan(f.amount(2, 0), lending.TfLoanLatePayment)
			require.Equal(f.t, loanAmounts{1, "1", "1", "0"}, f.loanAmounts())
			f.payLoan(f.amount(1, 0), 0)
		}},
		{"with an overpayment", lending.TfLoanOverpayment, func(f *vaultLoanFixture) {
			before := f.balance(f.borrower)
			f.payLoan(f.amount(3, 0), lending.TfLoanOverpayment)
			require.Equal(f.t, "2", before.Sub(f.balance(f.borrower)).String())
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newLoanBelowOneUnitPerInstalment(t, tc.loanFlags)
			for range zeroValuePayments - 2 {
				f.payLoan(f.amount(1, 0), 0)
				require.NotEqual(t, "0", f.loanAmounts().principal)
			}
			require.Equal(t, loanAmounts{2, "2", "1", "1"}, f.loanAmounts())
			tc.pay(f)
			require.Equal(t, loanAmounts{0, "0", "0", "0"}, f.loanAmounts())
		})
	}
}

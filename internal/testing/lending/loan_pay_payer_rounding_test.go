package lending_test

import (
	"testing"

	"github.com/LeJamon/go-xrpl/internal/ledger/state"
	jtx "github.com/LeJamon/go-xrpl/internal/testing"
	"github.com/LeJamon/go-xrpl/internal/tx/lending"
	"github.com/LeJamon/go-xrpl/internal/tx/vault"
	"github.com/stretchr/testify/require"
)

func singlePaymentTerms(principalAndFee string) func(*lending.LoanSet) {
	return func(set *lending.LoanSet) {
		zeroInterestTerms(principalAndFee, 1, 3_600, 0)(set)
		set.LoanServiceFee = &principalAndFee
	}
}

func (f *vaultLoanFixture) requirePaidOff(vaultAssets string) {
	f.t.Helper()
	require.Equal(f.t, loanAmounts{0, "0", "0", "0"}, f.loanAmounts())
	fields := decodeLendingEntry(f.t, f.env, f.vaultKey)
	require.Equal(f.t, vaultAssets, matrixNumber(f.t, fields, "AssetsAvailable").String())
	require.Equal(f.t, vaultAssets, matrixNumber(f.t, fields, "AssetsTotal").String())
}

func TestLoanPayDebitsThatRoundAwayStillPayOffTheLoan(t *testing.T) {
	f := newVaultBrokerFixture(t, vaultLoanScenario{
		version: vault.VaultVersionFixedPrecision, kind: "IOU", deposits: []int64{1_000_000}, issuerOwns: true,
	})
	f.env.Trust(f.borrower, f.amount(1, 30))
	f.env.PayIOU(f.issuer, f.borrower, f.issuer, f.asset.Currency, 2e19)
	before := f.balance(f.borrower)
	require.Equal(t, "2e19", before.String())

	f.openLoan(f.borrower, 0, singlePaymentTerms("5004"))
	require.Equal(t, before, f.balance(f.borrower))
	f.payLoan(f.amount(10_008, 0), 0)
	require.Equal(t, before, f.balance(f.borrower))
	f.requirePaidOff("1000000")
}

func TestLoanPayRoundsTheTotalDebit(t *testing.T) {
	const principal = "5000000000000002"
	scale := uint8(0)
	f := newVaultBrokerFixture(t, vaultLoanScenario{
		version: vault.VaultVersionCashBasis, kind: "IOU", deposits: []int64{7_000_000_000_000_000},
		withoutFix: true, scale: &scale, trust: 1_000_000_000_000_000_000,
	})
	f.env.Trust(f.issuer, state.NewIssuedAmountFromValue(1, 30, f.asset.Currency, f.borrower.Address))
	f.openLoan(f.borrower, 0, singlePaymentTerms(principal))
	f.env.PayIOU(f.borrower, f.issuer, f.issuer, f.asset.Currency, 2)
	require.Equal(t, "5e15", f.balance(f.borrower).String())
	setLendingV12(f.env, true)

	jtx.RequireTxSuccess(t, f.submitLoanPay(f.amount(10_000_000_000_000_010, 0), 0))
	require.Equal(t, "-5e15", f.balance(f.borrower).String())
	require.Equal(t, principal, f.balance(f.owner).String())
	f.requirePaidOff("7e15")
}

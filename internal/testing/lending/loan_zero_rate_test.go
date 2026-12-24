package lending_test

import (
	"strconv"
	"testing"

	"github.com/LeJamon/go-xrpl/internal/ledger/state"
	jtx "github.com/LeJamon/go-xrpl/internal/testing"
	"github.com/LeJamon/go-xrpl/internal/tx/lending"
	"github.com/LeJamon/go-xrpl/internal/tx/lending/lmath"
	"github.com/LeJamon/go-xrpl/internal/tx/ter"
	"github.com/LeJamon/go-xrpl/internal/tx/vault"
	"github.com/stretchr/testify/require"
)

func TestZeroRateLoanIsWorthItsPrincipal(t *testing.T) {
	const deposit = int64(4_000_000_000_000_000_000)
	for _, tc := range []struct {
		name       string
		version    uint8
		principal  int64
		payments   uint32
		withoutFix ter.Result
	}{
		{"legacy, value rounded above", vaultVersionLegacy, 907_570_483_007_799_151, 97, ter.TecINTERNAL},
		{"legacy, value rounded below", vaultVersionLegacy, 3_540_366_499_464_081_913, 30, ter.TesSUCCESS},
		{"cash basis, value rounded above", vault.VaultVersionCashBasis, 907_570_483_007_799_151, 97, ter.TecINTERNAL},
		{"cash basis, value rounded below", vault.VaultVersionCashBasis, 3_540_366_499_464_081_913, 30, ter.TecINVARIANT_FAILED},
	} {
		open := func(t *testing.T, withoutFix bool) (*vaultLoanFixture, jtx.TxResult) {
			f := newVaultBrokerFixture(t, vaultLoanScenario{version: tc.version, kind: "MPT", deposits: []int64{deposit}, withoutFix: withoutFix})
			return f, f.submitLoan(f.borrower, tc.principal, paymentTerms(tc.payments, 60))
		}

		t.Run(tc.name+"/"+lendingFixName(false), func(t *testing.T) {
			f, result := open(t, true)
			require.Equal(t, tc.withoutFix.String(), result.Code)
			if tc.withoutFix == ter.TesSUCCESS {
				value := matrixNumber(t, decodeLendingEntry(t, f.env, f.loanKey), "TotalValueOutstanding")
				require.Equal(t, "-1", value.Sub(lmath.FromInt(tc.principal)).String())
			}
		})

		t.Run(tc.name+"/"+lendingFixName(true), func(t *testing.T) {
			f, result := open(t, false)
			jtx.RequireTxSuccess(t, result)
			principal := strconv.FormatInt(tc.principal, 10)
			requireLoanOwes(t, f.env, f.loanKey, principal, principal, nil)

			instalment := (tc.principal + int64(tc.payments) - 1) / int64(tc.payments)
			for range tc.payments {
				left := matrixNumber(t, decodeLendingEntry(t, f.env, f.loanKey), "TotalValueOutstanding").ToInt64WithMode(state.RoundToNearest)
				f.payLoan(f.amount(min(instalment, left), 0), 0)
			}
			require.EqualValues(t, 0, f.balance(f.borrower).Signum())
			assets := strconv.FormatInt(deposit, 10)
			require.Equal(t, assets, f.vault().AssetsAvailable)
			require.Equal(t, assets, f.assetsTotal())
		})
	}
}

func TestZeroRateLoanOnGrownMPTVault(t *testing.T) {
	for _, tc := range []struct {
		fix  bool
		want ter.Result
	}{
		{false, ter.TecINTERNAL},
		{true, ter.TecLIMIT_EXCEEDED},
	} {
		t.Run(lendingFixName(tc.fix), func(t *testing.T) {
			f := newVaultLoanFixture(t, vaultLoanScenario{
				version: vault.VaultVersionFixedPrecision, kind: "MPT", deposits: []int64{9_000_000_000_000_000},
				withoutFix: true, investment: 946_000_000,
				terms: func(loan *lending.LoanSet) {
					paymentTerms(10, 60)(loan)
					lateRate := uint32(100_000)
					loan.LateInterestRate = &lateRate
				},
			})
			f.fund(f.borrower, 3_000_000_000_000_000_000)
			f.closePastDue(945_000_000)
			for range 10 {
				f.payLoan(f.amount(300_000_000_000_000_000, 0), lending.TfLoanLatePayment)
			}
			const principal = int64(907_570_483_007_799_151)
			require.Equal(t, "1492304511986301370", f.vault().AssetsAvailable)

			setLendingV12(f.env, tc.fix)
			require.Equal(t, tc.want.String(), f.submitLoan(f.borrower, principal, paymentTerms(97, 60)).Code)
		})
	}
}

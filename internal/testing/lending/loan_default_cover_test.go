package lending_test

import (
	"testing"

	"github.com/LeJamon/go-xrpl/internal/ledger/state"
	jtx "github.com/LeJamon/go-xrpl/internal/testing"
	"github.com/LeJamon/go-xrpl/internal/tx/lending"
	"github.com/LeJamon/go-xrpl/internal/tx/vault"
	"github.com/LeJamon/go-xrpl/keylet"
	"github.com/stretchr/testify/require"
)

func zeroInterestTerms(principal string, payments, interval, lateRate uint32) func(*lending.LoanSet) {
	return func(set *lending.LoanSet) {
		set.PrincipalRequested, set.PaymentTotal, set.PaymentInterval = principal, &payments, &interval
		if lateRate != 0 {
			set.LateInterestRate = &lateRate
		}
	}
}

func newCoarsenedVault(t *testing.T, withoutFix bool, openLoans func(*vaultLoanFixture)) *vaultLoanFixture {
	t.Helper()
	const lent = int64(700_000_000_000_000)
	scale, overdue := uint8(1), vaultLoanGrace+800*oneDay
	f := newVaultBrokerFixture(t, vaultLoanScenario{
		version: vault.VaultVersionFixedPrecision, kind: "IOU", deposits: []int64{899_999_000_000_000},
		withoutFix: withoutFix, investment: 20 * oneYear, scale: &scale, trust: 1_000_000_000_000_000_000,
	})
	f.fund(f.borrower, 10_000_000_000_000_000)
	f.fund(f.owner, 1_000)
	f.openLoan(f.borrower, lent, zeroInterestTerms("700000000000000", 5, overdue+oneDay, 100_000))
	loanA := f.loanKey
	due := decodeLendingEntry(t, f.env, loanA)["NextPaymentDueDate"].(uint32)
	f.env.CloseToParentCloseTime(due - oneDay)
	openLoans(f)
	loanB := f.loanKey

	f.loanKey = loanA
	f.env.CloseToParentCloseTime(due + overdue)
	f.payLoan(f.amount(7_000_000_000_000_000, 0), lending.TfLoanLatePayment)
	f.loanKey = loanB
	return f
}

func (f *vaultLoanFixture) coverAvailable() string {
	f.t.Helper()
	return matrixNumber(f.t, decodeLendingEntry(f.t, f.env, f.brokerKey), "CoverAvailable").String()
}

func (f *vaultLoanFixture) assetsAvailable() state.XRPLNumber {
	f.t.Helper()
	return matrixNumber(f.t, decodeLendingEntry(f.t, f.env, f.vaultKey), "AssetsAvailable")
}

func (f *vaultLoanFixture) bringCashUnderTenToTheFifteen(tenthsLoan keylet.Keylet) {
	f.t.Helper()
	target := state.NewXRPLNumberScaled(9_999_999_999_999_999, -1, state.MantissaScaleLarge, state.RoundToNearest)
	f.reachRedemption()
	excess := f.assetsAvailable().Sub(target).Add(state.NewXRPLNumberScaled(1, 0, state.MantissaScaleLarge, state.RoundToNearest))
	withdraw := vault.NewVaultWithdraw(f.holders[0].Address, f.vaultID, f.amount(excess.Mantissa(), excess.Exponent()))
	jtx.RequireTxSuccess(f.t, f.env.Submit(withdraw))

	defaulted := f.loanKey
	f.loanKey = tenthsLoan
	for f.assetsAvailable().Cmp(target) < 0 {
		f.payLoan(f.amount(1, -1), lending.TfLoanLatePayment)
		f.env.Close()
	}
	f.loanKey = defaulted
	require.Equal(f.t, target.String(), f.assetsAvailable().String())
}

func TestLoanDefaultCoverOnACoarsenedVault(t *testing.T) {
	const fullRate = uint32(100_000)
	for _, tc := range []struct {
		name            string
		coverRate       uint32
		cover           [2]int
		principal       string
		payments        uint32
		underPowerOfTen bool
		withoutFix      bool
		paid, left      string
		totalChange     string
	}{
		{"across a power of ten", fullRate, [2]int{5, 0}, "1", 1, true, false, "1.1", "3.9", "0.1"},
		{"across a power of ten without the fix", fullRate, [2]int{5, 0}, "1", 1, true, true, "0.1", "4.9", "-0.9"},
		{"below one unit", fullRate, [2]int{5, 0}, "0.5", 5, false, false, "1", "4", "0.5"},
		{"below one unit without the fix", fullRate, [2]int{5, 0}, "0.5", 5, false, true, "0", "5", "-0.5"},
		{"up to the whole cover", 9_999, [2]int{1, -1}, "1", 1, true, false, "0.1", "0", "-0.9"},
		{"across a power of ten, cover too small", fullRate, [2]int{1, 0}, "1", 1, true, false, "0.1", "0.9", "-0.9"},
		{"below one unit, cover too small", 9_999, [2]int{1, -1}, "1", 1, false, false, "0", "0.1", "-1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var tenthsLoan keylet.Keylet
			f := newCoarsenedVault(t, tc.withoutFix, func(f *vaultLoanFixture) {
				f.openLoan(f.borrower, 0, zeroInterestTerms("2", 20, oneDay, 0))
				tenthsLoan = f.loanKey
				f.createBroker(vaultLoanScenario{coverRateMinimum: tc.coverRate, coverRateLiquidation: fullRate})
				deposit := lending.NewLoanBrokerCoverDeposit(f.owner.Address, f.brokerID, f.amount(int64(tc.cover[0]), tc.cover[1]))
				jtx.RequireTxSuccess(t, f.env.Submit(deposit))
				f.openLoan(f.borrower, 0, zeroInterestTerms(tc.principal, tc.payments, oneDay, 0))
			})
			if tc.underPowerOfTen {
				f.bringCashUnderTenToTheFifteen(tenthsLoan)
			}
			available, total := f.assetsAvailable(), f.vault().AssetsTotalNumber(f.env.Rules())

			f.manageLoan(lending.TfLoanDefault)
			require.Equal(t, tc.paid, f.assetsAvailable().Sub(available).String())
			require.Equal(t, tc.left, f.coverAvailable())
			require.Equal(t, tc.totalChange, f.vault().AssetsTotalNumber(f.env.Rules()).Sub(total).String())
		})
	}
}

func TestLoanDefaultCoverOfHalfAnIntegralUnit(t *testing.T) {
	for _, tc := range []struct {
		name        string
		withoutFix  bool
		left, total string
	}{
		{"rounded up with fixLendingProtocolV1_2", false, "0", "901"},
		{"floored without fixLendingProtocolV1_2", true, "1", "900"},
	} {
		for _, kind := range []string{"XRP", "MPT"} {
			t.Run(tc.name+"/"+kind, func(t *testing.T) {
				f := newVaultLoanFixture(t, vaultLoanScenario{
					version: vault.VaultVersionFixedPrecision, kind: kind, deposits: []int64{1_000}, principal: 100,
					cover: 1, coverRateMinimum: 1_000, coverRateLiquidation: 50_000, withoutFix: tc.withoutFix,
				})
				f.defaultLoan()
				require.Equal(t, tc.left, f.coverAvailable())
				require.Equal(t, tc.total, f.assetsTotal())
			})
		}
	}
}

func TestLoanDefaultCoverStaysExactOnOlderVaults(t *testing.T) {
	for _, name := range []string{"legacy", "cash basis"} {
		for _, fix := range []bool{true, false} {
			t.Run(name+"/"+lendingFixName(fix), func(t *testing.T) {
				f := newVaultLoanFixture(t, vaultLoanScenario{
					version: vaultVersions[name], kind: "IOU", deposits: []int64{1_000}, principal: 1,
					cover: 5, coverRateMinimum: 100_000, coverRateLiquidation: 33_333, withoutFix: !fix,
				})
				f.defaultLoan()
				require.Equal(t, "4.66667", f.coverAvailable())
			})
		}
	}
}

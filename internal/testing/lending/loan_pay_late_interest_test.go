package lending_test

import (
	"fmt"
	"testing"

	"github.com/LeJamon/go-xrpl/internal/ledger/state"
	"github.com/LeJamon/go-xrpl/internal/tx/lending"
	"github.com/LeJamon/go-xrpl/internal/tx/ter"
	"github.com/LeJamon/go-xrpl/internal/tx/vault"
	"github.com/stretchr/testify/require"
)

const monthlyInterval = 30 * oneDay

type lateStep struct {
	due      uint32
	payments int
}

func forEachLateInterestCase(t *testing.T, run func(t *testing.T, version uint8, fix, fixAfterLoan bool)) {
	t.Helper()
	forEachVaultVersionAndLendingFix(t, func(t *testing.T, version uint8, fix bool) { run(t, version, fix, false) })
	for name, version := range vaultVersions {
		t.Run(name+"/fix enabled after the loan", func(t *testing.T) { run(t, version, true, true) })
	}
}

func openLateLoan(t *testing.T, s vaultLoanScenario, fixAfterLoan bool, terms func(*lending.LoanSet)) *vaultLoanFixture {
	t.Helper()
	s.withoutFix = s.withoutFix || fixAfterLoan
	f := newVaultBrokerFixture(t, s)
	f.fund(f.borrower, 2_000)
	f.openLoan(f.borrower, 0, terms)
	if fixAfterLoan {
		setLendingV12(f.env, true)
	}
	return f
}

func (f *vaultLoanFixture) payLateInterest(amount int64) string {
	f.t.Helper()
	cashAndSchedule := func() (cash, scheduled state.XRPLNumber) {
		loan := decodeLendingEntry(f.t, f.env, f.loanKey)
		return matrixNumber(f.t, decodeLendingEntry(f.t, f.env, f.vaultKey), "AssetsAvailable"),
			matrixNumber(f.t, loan, "TotalValueOutstanding").Sub(matrixNumber(f.t, loan, "ManagementFeeOutstanding"))
	}
	cashBefore, scheduledBefore := cashAndSchedule()
	f.payLoan(f.amount(amount, 0), lending.TfLoanLatePayment)
	cash, scheduled := cashAndSchedule()
	return cash.Sub(cashBefore).Sub(scheduledBefore.Sub(scheduled)).String()
}

func TestLateInterestOfACatchUp(t *testing.T) {
	for _, tc := range []struct {
		name                             string
		steps                            []lateStep
		oncePerSecond, fromEachDueDate   string
		olderVault, olderVaultWithoutFix string
		eachOncePerSecond                []string
	}{
		{
			"three on day 61", []lateStep{{61 * oneDay, 3}},
			"24.065801", "35.605605", "35.605605022833", "35.605605022831",
			[]string{"12.854799", "10.882196", "0.328806"},
		},
		{
			"one on day 45, two on day 61", []lateStep{{45 * oneDay, 1}, {61 * oneDay, 2}},
			"23.539773", "29.293276", "29.29327625571", "29.293276255708", nil,
		},
		{
			"two on day 45, one on day 63", []lateStep{{45 * oneDay, 2}, {63 * oneDay, 1}},
			"18.739811", "24.164508", "24.164509132421", "24.16450913242", nil,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			forEachLateInterestCase(t, func(t *testing.T, version uint8, fix, fixAfterLoan bool) {
				f := openLateLoan(t, vaultLoanScenario{
					version: version, kind: "IOU", deposits: []int64{2_000}, withoutFix: !fix, investment: 2 * oneYear,
				}, fixAfterLoan, zeroInterestTerms("1200", 12, monthlyInterval, 12_000))
				firstDue := decodeLendingEntry(t, f.env, f.loanKey)["NextPaymentDueDate"].(uint32)
				before := matrixNumber(t, decodeLendingEntry(t, f.env, f.vaultKey), "AssetsTotal")

				paid := uint32(0)
				var charged []string
				for _, step := range tc.steps {
					f.env.CloseToParentCloseTime(firstDue + step.due + 10)
					for range step.payments {
						charged = append(charged, f.payLateInterest(200))
						paid++
						loan := decodeLendingEntry(t, f.env, f.loanKey)
						left := f.amount(int64(1_200-100*paid), 0).Value()
						require.Equal(t, left, matrixNumber(t, loan, "PrincipalOutstanding").String())
						require.Equal(t, left, matrixNumber(t, loan, "TotalValueOutstanding").String())
						require.Equal(t, firstDue+paid*monthlyInterval, loan["NextPaymentDueDate"])
					}
				}

				want := tc.olderVault
				switch fixedPrecision := version == vault.VaultVersionFixedPrecision; {
				case fixedPrecision && fix:
					want = tc.oncePerSecond
					if tc.eachOncePerSecond != nil {
						require.Equal(t, tc.eachOncePerSecond, charged)
					}
				case fixedPrecision:
					want = tc.fromEachDueDate
				case !fix:
					want = tc.olderVaultWithoutFix
				}
				after := matrixNumber(t, decodeLendingEntry(t, f.env, f.vaultKey), "AssetsTotal")
				require.Equal(t, want, after.Sub(before).String())
			})
		})
	}
}

func TestLateInterestOfTheFinalInstalment(t *testing.T) {
	forEachLateInterestCase(t, func(t *testing.T, version uint8, fix, fixAfterLoan bool) {
		f := openLateLoan(t, vaultLoanScenario{
			version: version, kind: "IOU", deposits: []int64{2_000}, withoutFix: !fix, investment: 2 * oneYear,
		}, fixAfterLoan, zeroInterestTerms("1000", 2, monthlyInterval, 12_000))
		f.payLoan(f.amount(500, 0), 0)
		f.closePastDue(75*oneDay + 10)

		want := "12.328786149163"
		if version == vault.VaultVersionFixedPrecision {
			want = "12.328786"
			if fix {
				want = "12.328787"
			}
		}
		require.Equal(t, want, f.payLateInterest(1_000))
		require.Zero(t, f.loanLoss().remaining)
	})
}

func TestLateInterestOfAnInstalmentWithoutPrincipal(t *testing.T) {
	terms := func(set *lending.LoanSet) {
		feeOnlyTerms(set)
		lateRate := uint32(100_000)
		set.LateInterestRate = &lateRate
	}
	for name, version := range vaultVersions {
		for _, fixAfterLoan := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/fix enabled after the loan %t", name, fixAfterLoan), func(t *testing.T) {
				f := openLateLoan(t, vaultLoanScenario{
					version: version, kind: "MPT", deposits: []int64{1_000}, managementFeeRate: 10_000, investment: 14 * oneYear,
				}, fixAfterLoan, terms)
				f.closePastDue(2*oneYear + oneYear/2 + 10)

				want := []string{"6", "4", "2"}
				if version == vault.VaultVersionFixedPrecision {
					want = []string{"2", "2", "2"}
				}
				before := decodeLendingEntry(t, f.env, f.loanKey)
				for i, interest := range want {
					require.Equal(t, interest, f.payLateInterest(10))
					if i == 0 {
						after := decodeLendingEntry(t, f.env, f.loanKey)
						require.Equal(t, before["PrincipalOutstanding"], after["PrincipalOutstanding"])
						require.Equal(t, before["ManagementFeeOutstanding"], after["ManagementFeeOutstanding"])
					}
				}
			})
		}
	}
}

func TestCatchUpPaymentBelowTheAmountDueIsInsufficient(t *testing.T) {
	f := openLateLoan(t, vaultLoanScenario{
		version: vault.VaultVersionFixedPrecision, kind: "MPT", deposits: []int64{2_000}, investment: 2 * oneYear,
	}, false, zeroInterestTerms("1200", 12, monthlyInterval, 12_000))
	f.closePastDue(61*oneDay + 10)
	require.Equal(t, ter.TecINSUFFICIENT_PAYMENT.String(), f.submitLoanPay(f.amount(112, 0), lending.TfLoanLatePayment).Code)
	require.Equal(t, "13", f.payLateInterest(113))
}

func TestLatePenaltyKeepsTheLossOfAStillLateLoan(t *testing.T) {
	const interval = uint32(100_000)
	for _, tc := range []struct {
		kind, withFix, withoutFix string
	}{
		{"XRP", "5", "8"},
		{"IOU", "4.1224", "7.928082"},
		{"MPT", "5", "8"},
	} {
		for _, fix := range []bool{true, false} {
			t.Run(tc.kind+"/"+lendingFixName(fix), func(t *testing.T) {
				f := newVaultBrokerFixture(t, vaultLoanScenario{
					version: vault.VaultVersionFixedPrecision, kind: tc.kind, deposits: []int64{10_000}, withoutFix: !fix,
				})
				f.fund(f.borrower, 1_000)
				f.openLoan(f.borrower, 0, func(set *lending.LoanSet) {
					zeroInterestTerms("1000", 5, interval, 100_000)(set)
					fee := "3"
					set.LatePaymentFee = &fee
				})
				f.closePastDue(5*interval/2 + 10)
				f.manageLoan(lending.TfLoanImpair)
				f.closePastDue(5*interval/2 + 20)

				interest, loss := tc.withoutFix, loanLoss{false, 4, "0"}
				if fix {
					interest, loss = tc.withFix, loanLoss{true, 4, "800"}
				}
				require.Equal(t, interest, f.payLateInterest(211))
				require.Equal(t, loss, f.loanLoss())
				require.Equal(t, "800", f.deployed())
			})
		}
	}
}

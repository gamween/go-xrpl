package lmath

import (
	"testing"

	"github.com/LeJamon/go-xrpl/internal/ledger/state"
)

func TestTenthBipsOfValueRoundsEachStepDown(t *testing.T) {
	for _, tc := range []struct {
		name      string
		value     N
		tenthBips uint32
		want      N
	}{
		{"product past 19 digits", num(1428571428571428571, 0), 77, num(1099999999999999999, -3)},
		{"19-digit product", num(1234567890123456789, 0), 1, num(1234567890123456789, -5)},
		{"whole value", num(123, 0), 100_000, num(123, 0)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			eq(t, "share", TenthBipsOfValueRounded(tc.value, tc.tenthBips, state.RoundDownward), tc.want)
		})
	}
}

func TestStepRoundingOfFeesAndCharges(t *testing.T) {
	iou, mpt := Asset{Integral: false}, Asset{Integral: true}
	interest := num(922500000010005, -5)
	managementFee := func(value N, rate uint32, scale int) func(Rules) N {
		return func(rules Rules) N { return computeManagementFee(rules, iou, value, rate, scale) }
	}
	fullPayment := func(principal, rate N, now, interval, closeRate uint32) func(Rules) N {
		return func(rules Rules) N {
			return ComputeFullPaymentInterest(rules, principal, rate, now, interval, 1000, 900, closeRate)
		}
	}

	for _, tc := range []struct {
		name       string
		compute    func(Rules) N
		withoutFix N
		withFix    N
	}{
		{"management fee", managementFee(interest, 9_999, -6), num(922407750010004, -6), num(922407750010003, -6)},
		{"management fee on nothing", managementFee(num(0, 0), 9_999, -6), num(0, 0), num(0, 0)},
		{"management fee at a coarser scale", managementFee(num(199, 0), 10_000, 1), num(10, 0), num(10, 0)},
		{"management fee below one unit", managementFee(num(9, 0), 10_000, 0), num(0, 0), num(0, 0)},
		{
			"management fee on overpayment interest",
			func(rules Rules) N {
				return computeOverpaymentComponents(rules, iou, -6, interest, 100_000, 0, 9_999).TrackedManagementFeeDelta
			},
			num(922407750010004, -6), num(922407750010003, -6),
		},
		{
			"overpayment fee",
			func(rules Rules) N {
				return computeOverpaymentComponents(rules, mpt, 0, num(1428571428571429222, 0), 0, 77, 0).UntrackedManagementFee
			},
			num(1100000000000001, 0), num(1100000000000000, 0),
		},
		{
			"overpayment interest",
			func(rules Rules) N {
				return computeOverpaymentComponents(rules, mpt, 0, num(1428571428571429222, 0), 77, 0, 0).UntrackedInterest
			},
			num(1100000000000001, 0), num(1100000000000000, 0),
		},
		{
			"late interest of one unit",
			func(rules Rules) N {
				return loanLatePaymentInterest(num(365, 0), 100_000, 86_400, 0, rules.stepRounding())
			},
			num(1, 0), num(999999999999999999, -18),
		},
		{
			"late payment interest",
			func(rules Rules) N {
				late, _ := computeLatePayment(rules, mpt, 86_400, num(1234567890123457123, 0), 0,
					ExtendedPaymentComponents{}, 100_000, 0, num(0, 0), num(1234567890123457123, 0), 0)
				return late.UntrackedInterest
			},
			num(3382377781160157, 0), num(3382377781160156, 0),
		},
		{
			"full payment, one month",
			fullPayment(num(1000, 0), num(5, -2), 2000, month, 0),
			num(1929012345679012346, -20), num(1929012345679012345, -20),
		},
		{
			"full payment, one month and a penalty",
			fullPayment(num(1000, 0), num(5, -2), 2000, month, 10_000),
			num(1000192901234567901, -16), num(1000192901234567901, -16),
		},
		{
			"full payment, penalty below a unit",
			fullPayment(num(1428571428571428571, 0), num(0, 0), 2000, month, 77),
			num(1100000000000000, 0), num(1099999999999999999, -3),
		},
		{
			"full payment, penalty above a unit",
			fullPayment(num(1428571428571428572, 0), num(0, 0), 2000, month, 77),
			num(1100000000000000, 0), num(1100000000000000, 0),
		},
		{
			"full payment, accrued interest below a unit",
			fullPayment(num(1428571428571428571, 0), num(1, 0), 1077, 100_000, 0),
			num(1100000000000000, 0), num(1099999999999999999, -3),
		},
		{
			"full payment, accrued interest above a unit",
			fullPayment(num(1428571428571428572, 0), num(1, 0), 1077, 100_000, 0),
			num(1100000000000000, 0), num(1100000000000000, 0),
		},
		{
			"full payment, sum below a unit",
			fullPayment(num(1000000000099996, 0), num(1, 0), 1001, 1, 1),
			num(1000010000099997, 0), num(1000010000099996999, -3),
		},
		{
			"full payment, sum above a unit",
			fullPayment(num(1000000000000004, 0), num(1, 0), 1001, 1, 1),
			num(1000010000000004, 0), num(1000010000000004, 0),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			eq(t, "without fixLendingProtocolV1_2", tc.compute(Rules{FixCleanup3_2_0: true}), tc.withoutFix)
			eq(t, "with fixLendingProtocolV1_2", tc.compute(Rules{FixCleanup3_2_0: true, FixLendingProtocolV1_2: true}), tc.withFix)
		})
	}
}

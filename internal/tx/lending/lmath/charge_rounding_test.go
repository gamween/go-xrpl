package lmath

import (
	"fmt"
	"testing"

	"github.com/LeJamon/go-xrpl/internal/tx/ter"
)

func TestLateInterestRoundsUp(t *testing.T) {
	const day = 86_400
	thousand := loanTerms{asset: mpt, principal: num(1_000, 0), interestRate: 10_000, interval: month, payments: 12}
	wholeUnits := loanTerms{asset: mpt, principal: num(365, 0), interestRate: 10_000, interval: month, payments: 12}
	lastPayment := loanTerms{asset: iou, principal: num(500, 0), interval: month, payments: 1, scale: -6}
	for _, tc := range []struct {
		name                string
		terms               loanTerms
		lateRate            uint32
		overdue             uint32
		withoutFix, withFix N
	}{
		{"below one unit", thousand, 1_000, 10, num(0, 0), num(1, 0)},
		{"no late rate", thousand, 0, 10, num(0, 0), num(0, 0)},
		{"exactly one unit", wholeUnits, 100_000, day, num(1, 0), num(1, 0)},
		{"exactly seven units", wholeUnits, 100_000, 7 * day, num(7, 0), num(7, 0)},
		{"last instalment", lastPayment, 12_000, 75*day + 10, num(12_328_786, -6), num(12_328_787, -6)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, run := range []struct {
				name  string
				rules Rules
				want  N
			}{
				{"without fixLendingProtocolV1_2", withoutV12, tc.withoutFix},
				{"with fixLendingProtocolV1_2", withV12, tc.withFix},
			} {
				t.Run(run.name, func(t *testing.T) {
					loan := tc.terms.open(t, run.rules)
					loan.LateInterestRate = tc.lateRate
					amount := tc.terms.instalment(loan).Add(run.want)
					parts, result := LoanMakePayment(run.rules, tc.terms.asset, loan.NextPaymentDueDate+tc.overdue, loan, 0, amount, PaymentLate)
					if result != ter.TesSUCCESS {
						t.Fatalf("late payment of %s: got %s, want tesSUCCESS", amount, result)
					}
					eq(t, "late interest", parts.ValueChange, run.want)
				})
			}
		})
	}
}

func TestFullPaymentInterestRoundsUp(t *testing.T) {
	terms := loanTerms{asset: iou, principal: num(1_000_000_000_249_111, 0), interestRate: 12_000, interval: month, payments: 12}
	for _, tc := range []struct {
		name  string
		rules Rules
		want  N
	}{
		{"without fixLendingProtocolV1_2", withoutV12, num(10_000_038_054_241, 0)},
		{"with fixLendingProtocolV1_2", withV12, num(10_000_038_054_242, 0)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			loan := terms.open(t, tc.rules)
			loan.CloseInterestRate = 1_000
			due, now := loan.PrincipalOutstanding.Add(tc.want), loan.StartDate+10
			if _, result := LoanMakePayment(tc.rules, terms.asset, now, loan, 0, due.Sub(num(1, 0)), PaymentFull); result != ter.TecINSUFFICIENT_PAYMENT {
				t.Fatalf("one unit short: got %s, want tecINSUFFICIENT_PAYMENT", result)
			}
			parts, result := LoanMakePayment(tc.rules, terms.asset, now, loan, 0, due, PaymentFull)
			if result != ter.TesSUCCESS {
				t.Fatalf("full payment: got %s, want tesSUCCESS", result)
			}
			eq(t, "interest", parts.InterestPaid, tc.want)
			requirePaidOff(t, loan)
		})
	}
}

func TestOverpaymentChargesRoundUp(t *testing.T) {
	for _, tc := range []struct {
		feeRate, interestRate uint32
		overpayment           int64
		fee, interest         int64
	}{
		{1_000, 1_000, 3, 1, 1},
		{1_000, 0, 2, 1, 0},
		{0, 1_000, 2, 0, 1},
		{0, 0, 1, 0, 0},
		{1_000, 1_000, 100, 1, 1},
		{1_000, 1_000, 101, 2, 2},
	} {
		t.Run(fmt.Sprintf("%d with rates %d and %d", tc.overpayment, tc.feeRate, tc.interestRate), func(t *testing.T) {
			parts := func(rules Rules) ExtendedPaymentComponents {
				return computeOverpaymentComponents(rules, mpt, 0, num(tc.overpayment, 0), tc.interestRate, tc.feeRate, 0)
			}
			without, with := parts(withoutV12), parts(withV12)
			nearest := func(rate uint32) N { return num((tc.overpayment*int64(rate)+50_000)/100_000, 0) }
			eq(t, "fee without the fix", without.UntrackedManagementFee, nearest(tc.feeRate))
			eq(t, "interest without the fix", without.UntrackedInterest, nearest(tc.interestRate))
			eq(t, "fee", with.UntrackedManagementFee, num(tc.fee, 0))
			eq(t, "interest", with.UntrackedInterest, num(tc.interest, 0))
			eq(t, "principal", with.TrackedPrincipalDelta, num(tc.overpayment-tc.fee-tc.interest, 0))
		})
	}
}

func TestFullPayoffChargesPrincipalAndInterestRoundedUp(t *testing.T) {
	t.Run("one unit of interest", func(t *testing.T) {
		terms := loanTerms{asset: iou, principal: num(80, 0), interestRate: 7_918, interval: month, payments: 4}
		loan := terms.open(t, withV12)
		loan.CloseInterestRate = 1
		terms.pay(t, withV12, loan, num(21, 0), PaymentRegular)
		requireOwed(t, loan, num(61, 0), num(61, 0), num(0, 0))

		parts, result := LoanMakePayment(withV12, terms.asset, loan.StartDate+2_134_673, loan, 0, num(100, 0), PaymentFull)
		if result != ter.TesSUCCESS {
			t.Fatalf("full payment: got %s, want tesSUCCESS", result)
		}
		eq(t, "principal", parts.PrincipalPaid, num(61, 0))
		eq(t, "interest", parts.InterestPaid, num(1, 0))
		eq(t, "fee", parts.FeePaid, num(0, 0))
	})

	t.Run("the same with and without a management fee", func(t *testing.T) {
		terms := loanTerms{asset: mpt, principal: num(1_333, 0), interestRate: 150, interval: year, payments: 20}
		for feeRate, feeLeft := range map[uint32]N{0: num(0, 0), 10_000: num(2, 0)} {
			terms.feeRate = feeRate
			loan := terms.open(t, withV12)
			for range 7 {
				terms.pay(t, withV12, loan, terms.instalment(loan), PaymentRegular)
			}
			requireOwed(t, loan, num(881, 0), num(871, 0), feeLeft)

			parts := terms.pay(t, withV12, loan, num(881, 0), PaymentFull)
			eq(t, "principal", parts.PrincipalPaid, num(871, 0))
			eq(t, "interest", parts.InterestPaid, num(0, 0))
			eq(t, "fee", parts.FeePaid, num(0, 0))
		}
	})

	t.Run("without the management fee left owed", func(t *testing.T) {
		terms := loanTerms{asset: iou, principal: num(6, 0), interestRate: 14_500, interval: year, payments: 16, feeRate: 10_000}
		loan := terms.open(t, withV12)
		for range 13 {
			terms.pay(t, withV12, loan, num(1, 0), PaymentRegular)
		}
		requireOwed(t, loan, num(3, 0), num(2, 0), num(1, 0))

		parts := terms.pay(t, withV12, loan, num(4, 0), PaymentFull)
		eq(t, "principal", parts.PrincipalPaid, num(2, 0))
		eq(t, "interest", parts.InterestPaid, num(0, 0))
		eq(t, "fee", parts.FeePaid, num(0, 0))
	})
}

func TestSmallestOverpayment(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		feeRate, interestRate uint32
		minimum               int64
	}{
		{"fee and interest", 1_000, 1_000, 3},
		{"fee", 1_000, 0, 2},
		{"interest", 0, 1_000, 2},
		{"no rates", 0, 0, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			terms := loanTerms{asset: mpt, principal: num(1_000, 0), interestRate: 10_000, interval: month, payments: 12, overpaymentFee: tc.feeRate, overpaymentRate: tc.interestRate}
			overpay := func(rules Rules, extra int64) (paid N, applied bool) {
				loan := terms.open(t, rules)
				before := loan.PeriodicPayment
				parts := terms.pay(t, rules, loan, terms.instalment(loan).Add(num(extra, 0)), PaymentOverpayment)
				return parts.PrincipalPaid.Add(parts.InterestPaid).Add(parts.FeePaid), !loan.PeriodicPayment.Equal(before)
			}
			for _, extra := range []int64{tc.minimum - 1, tc.minimum} {
				paid, applied := overpay(withV12, extra)
				want := num(88, 0)
				if extra == tc.minimum {
					want = num(88+extra, 0)
				}
				eq(t, "paid", paid, want)
				if applied != (extra == tc.minimum) {
					t.Errorf("overpayment of %d: got applied %t, want %t", extra, applied, !applied)
				}
			}
			if _, applied := overpay(withoutV12, 1); !applied {
				t.Error("overpayment of 1 ignored without fixLendingProtocolV1_2")
			}
		})
	}
}

func TestChargesRoundedUpCanLiftTheFeeByAFraction(t *testing.T) {
	const lateBy = 2_592
	terms := loanTerms{asset: iou, principal: num(1_945, 0), interestRate: 19_586, interval: month, payments: 7, feeRate: 8_628}
	loan := terms.open(t, withV12)
	interest, fee := num(0, 0), num(0, 0)
	pay := func(now uint32, amount N, paymentType LoanPaymentType) {
		t.Helper()
		parts, result := LoanMakePayment(withV12, terms.asset, now, loan, terms.feeRate, amount, paymentType)
		if result != ter.TesSUCCESS {
			t.Fatalf("payment of %s: got %s, want tesSUCCESS", amount, result)
		}
		interest, fee = interest.Add(parts.InterestPaid), fee.Add(parts.FeePaid)
	}
	pay(loan.StartDate, terms.instalment(loan), PaymentRegular)
	now := loan.NextPaymentDueDate + lateBy
	pay(now, terms.instalment(loan), PaymentLate)
	pay(now, terms.instalment(loan), PaymentRegular)
	requireOwed(t, loan, num(1_185, 0), num(1_138, 0), num(4, 0))
	pay(now, num(2_000, 0), PaymentFull)

	eq(t, "fee", fee, num(7, 0))
	eq(t, "interest and fee", interest.Add(fee), num(81, 0))
}

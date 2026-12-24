package lmath

import (
	"fmt"
	"slices"
	"testing"

	"github.com/LeJamon/go-xrpl/internal/tx/ter"
)

func (l loanTerms) payAtLeast(t *testing.T, loan *LoanAccount, amount N, paymentType LoanPaymentType, raised *int) LoanPaymentParts {
	t.Helper()
	if instalment := l.instalment(loan); amount.Cmp(instalment) < 0 {
		*raised++
		amount = instalment
	}
	return l.pay(t, withV12, loan, amount, paymentType)
}

func TestOverpaymentReamortizesValueAndFee(t *testing.T) {
	withoutV12or320 := withoutV12
	withoutV12or320.FixCleanup3_2_0 = false
	for _, tc := range []struct {
		name                    string
		rules                   Rules
		managementRate, feeRate uint32
		principal, interest     N
		interestCut, feeCut     N
	}{
		{"no fee", withV12, 0, 0, num(45, 0), num(5, 0), num(205_922, -5), num(0, 0)},
		{"management fee", withV12, 10_000, 0, num(45, 0), num(45, -1), num(185_329, -5), num(20_593, -5)},
		{"both fees", withV12, 10_000, 10_000, num(40, 0), num(45, -1), num(164_736, -5), num(18_305, -5)},
		{"both fees without fixLendingProtocolV1_2", withoutV12, 10_000, 10_000, num(40, 0), num(45, -1), num(164_738, -5), num(18_303, -5)},
		{"both fees without fixCleanup3_2_0 either", withoutV12or320, 10_000, 10_000, num(40, 0), num(45, -1), num(164_737, -5), num(18_304, -5)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			terms := loanTerms{asset: iou, principal: num(1_000, 0), interestRate: 10_000, interval: month, payments: 10, feeRate: tc.managementRate, scale: -5}
			before := terms.open(t, tc.rules)
			loan := *before
			components := computeOverpaymentComponents(tc.rules, terms.asset, terms.scale, num(50, 0), 10_000, tc.feeRate, terms.feeRate)
			parts, ok, _ := doOverpayment(tc.rules, terms.asset, terms.scale, components, &loan, terms.periodicRate(), terms.payments, terms.feeRate)
			if !ok {
				t.Fatal("overpayment ignored")
			}
			eq(t, "principal paid", parts.PrincipalPaid, tc.principal)
			eq(t, "interest paid", parts.InterestPaid, tc.interest)
			eq(t, "value change", parts.ValueChange, tc.interest.Sub(tc.interestCut))
			eq(t, "principal cut", before.PrincipalOutstanding.Sub(loan.PrincipalOutstanding), tc.principal)
			eq(t, "fee cut", before.ManagementFeeOutstanding.Sub(loan.ManagementFeeOutstanding), tc.feeCut)
			eq(t, "value cut", before.TotalValueOutstanding.Sub(loan.TotalValueOutstanding), tc.principal.Add(tc.interestCut).Add(tc.feeCut))
		})
	}
}

func TestSmallOverpaymentKeepsTheManagementFee(t *testing.T) {
	for _, tc := range []struct {
		name  string
		asset Asset
		scale int
	}{
		{"MPT", mpt, 0},
		{"IOU", iou, -2},
	} {
		for _, extra := range []int64{1, 2, 47} {
			t.Run(fmt.Sprintf("%s, %d units", tc.name, extra), func(t *testing.T) {
				units := func(count int64) N { return num(count, tc.scale) }
				terms := loanTerms{asset: tc.asset, principal: units(1_000), interestRate: 10_000, interval: month, payments: 6, feeRate: 7_416, scale: tc.scale}
				loan := terms.open(t, withV12)
				terms.pay(t, withV12, loan, terms.instalment(loan), PaymentRegular)
				terms.pay(t, withV12, loan, terms.instalment(loan).Add(units(extra)), PaymentOverpayment)
				requireOwed(t, loan, units(686-extra), units(673-extra), units(2))
				requireValidSchedule(t, terms, loan)
			})
		}
	}
}

func TestOverpaymentLeavesPrincipalForTheLastInstalment(t *testing.T) {
	terms := loanTerms{asset: iou, principal: num(312, 0), interestRate: 10_000, interval: month, payments: 6, feeRate: 10_000}
	for _, tc := range []struct {
		name                                  string
		prepaid                               int
		amount, charged, valueLeft, principal int64
	}{
		{"after four instalments, all the principal", 4, 54 + 53, 54, 54, 53},
		{"in one payment, all the principal", 0, 268 + 53, 268, 54, 53},
		{"in one payment, all the principal but one unit", 0, 268 + 52, 320, 2, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			loan := terms.open(t, withV12)
			for range tc.prepaid {
				terms.pay(t, withV12, loan, num(54, 0), PaymentRegular)
			}
			parts := terms.pay(t, withV12, loan, num(tc.amount, 0), PaymentOverpayment)
			eq(t, "charged", parts.PrincipalPaid.Add(parts.InterestPaid).Add(parts.FeePaid), num(tc.charged, 0))
			requireOwed(t, loan, num(tc.valueLeft, 0), num(tc.principal, 0), num(1, 0))
			terms.pay(t, withV12, loan, num(tc.valueLeft, 0), PaymentRegular)
			requirePaidOff(t, loan)
		})
	}
}

func TestOverpaymentsKeepTheRoundingOwed(t *testing.T) {
	terms := loanTerms{asset: iou, principal: num(10_000, 0), interestRate: 20_000, interval: month, payments: 24}
	paid, raised, loan := num(0, 0), 0, terms.open(t, withV12)
	for i, amount := range []int64{
		542, 521, 505, 521, 504, 504, 531, 502, 525, 500, 533, 497,
		527, 529, 515, 493, 517, 504, 499, 475, 508, 470, 451, 451,
	} {
		paymentType := PaymentOverpayment
		if i >= 22 {
			paymentType = PaymentRegular
		}
		parts := terms.payAtLeast(t, loan, num(amount, 0), paymentType, &raised)
		paid = paid.Add(parts.PrincipalPaid).Add(parts.InterestPaid)
	}
	requirePaidOff(t, loan)
	eq(t, "paid", paid, num(12_161, 0))
	if raised != 11 {
		t.Errorf("amounts below the instalment due: got %d, want 11", raised)
	}
}

func TestManagementFeeStaysWithinItsRate(t *testing.T) {
	terms := loanTerms{
		asset: iou, principal: num(10_000, 0), interestRate: 20_000, interval: month, payments: 360,
		feeRate: 10_000, overpaymentRate: 18_235,
	}
	interest, fee, raised, loan := num(0, 0), num(0, 0), 0, terms.open(t, withV12)
	pay := func(amount int64, paymentType LoanPaymentType) {
		parts := terms.payAtLeast(t, loan, num(amount, 0), paymentType, &raised)
		interest, fee = interest.Add(parts.InterestPaid), fee.Add(parts.FeePaid)
	}
	for i, amount := range []int64{
		1_165, 166, 171, 166, 166, 165, 10_165, 165, 10_163, 162, 163, 162, 163,
		163, 163, 164, 163, 162, 162, 163, 164, 163, 163, 164, 163, 163,
		164, 163, 163, 163, 164, 163, 163, 10_161, 168, 166, 166, 168, 166,
		168, 168, 168, 161, 167, 162, 1_160, 162, 161, 164, 10_160, 158, 157,
		159, 163, 159, 176, 176, 176, 162, 155, 162, 161, 174, 174, 173,
		159, 154, 154, 1_152, 150, 149, 151, 149, 149, 149, 149, 149, 149,
		149, 149, 151, 149, 149, 150, 1_148, 133, 133, 133, 133, 133, 134,
	} {
		if loan.PaymentRemaining == 0 {
			break
		}
		paymentType := PaymentOverpayment
		if i == 9 || i == 42 || i == 59 || i == 70 || (i >= 72 && i <= 79) || i >= 85 {
			paymentType = PaymentRegular
		}
		pay(amount, paymentType)
	}
	for loan.PaymentRemaining > 0 {
		pay(0, PaymentRegular)
	}
	eq(t, "fee", fee, num(4_863, 0))
	eq(t, "interest", interest, num(43_967, 0))
	if raised != 35 {
		t.Errorf("amounts below the instalment due: got %d, want 35", raised)
	}
}

func TestOverpaymentValueFollowsTheNewSchedule(t *testing.T) {
	for _, tc := range []struct {
		name    string
		terms   loanTerms
		extra   N
		overpay []uint32
		ignored uint32
	}{
		{"IOU", loanTerms{asset: iou, principal: num(100_000, 0), interestRate: 10_000, payments: 24, feeRate: 1_000, scale: -6}, num(1_234_567, -2), []uint32{3, 9, 15, 21}, 0},
		{"IOU on a finer scale", loanTerms{asset: iou, principal: num(100_000, 0), interestRate: 10_000, payments: 24, feeRate: 1_000, scale: -10}, num(1_234_567, -2), []uint32{3, 9, 15, 21}, 15},
		{"16 digits", loanTerms{asset: iou, principal: num(1_234_567_890_123, -2), interestRate: 7_500, payments: 12, feeRate: 1_000, scale: -2}, num(987_654_321, -2), []uint32{2, 5, 10}, 0},
		{"MPT", loanTerms{asset: mpt, principal: num(1_000_003, 0), interestRate: 9_000, payments: 12, feeRate: 2_500}, num(12_345, 0), []uint32{1, 4, 7, 10}, 0},
		{"zero interest", loanTerms{asset: iou, principal: num(1_001, 0), payments: 10}, num(3, 0), []uint32{1, 4}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			terms := tc.terms
			terms.interval = month
			loan := terms.open(t, withV12)
			loan.LoanServiceFee = num(1, 0)
			above := 0
			for transaction := uint32(1); loan.PaymentRemaining > 0; transaction++ {
				amount := terms.instalment(loan).Add(loan.LoanServiceFee)
				if !slices.Contains(tc.overpay, transaction) {
					terms.pay(t, withV12, loan, amount, PaymentRegular)
					continue
				}
				before := loan.PeriodicPayment
				terms.pay(t, withV12, loan, amount.Add(tc.extra), PaymentOverpayment)
				if loan.PaymentRemaining == 0 {
					break
				}
				if applied := loan.PeriodicPayment.Cmp(before) < 0; applied == (transaction == tc.ignored) {
					t.Fatalf("overpayment %d: got applied %t, want %t", transaction, applied, !applied)
				}
				if transaction == tc.ignored {
					continue
				}
				if terms.interestRate == 0 {
					requireOwed(t, loan, loan.PrincipalOutstanding, loan.PrincipalOutstanding, num(0, 0))
					continue
				}
				if excess := loan.TotalValueOutstanding.Sub(terms.paymentsLeftValue(loan)); !excess.IsZero() {
					eq(t, "value above the schedule", excess, num(1, loan.LoanScale))
					above++
				}
			}
			requirePaidOff(t, loan)
			if keeps := terms.interestRate != 0; (above > 0) != keeps {
				t.Errorf("values above the schedule: got %d", above)
			}
		})
	}
}

func TestOverpaymentsOfALoanUnderchargedBeforeTheFix(t *testing.T) {
	terms := loanTerms{asset: mpt, principal: num(5, 15), interestRate: 1, interval: 68, payments: 2_000, feeRate: 10_000}
	loan := terms.open(t, withoutV12)
	requireOwed(t, loan, num(5_000_000_006_575_359, 0), num(5, 15), num(657_535, 0))
	eq(t, "PeriodicPayment", loan.PeriodicPayment, num(2_500_000_003_287_679_468, -6))

	terms.pay(t, withV12, loan, terms.instalment(loan), PaymentRegular)
	requireOwed(t, loan, num(4_997_500_006_572_072, 0), num(4_997_499_999_996_713, 0), num(657_535, 0))

	overpay := func() bool {
		before := loan.PeriodicPayment
		terms.pay(t, withV12, loan, terms.instalment(loan).Add(num(2, 12)), PaymentOverpayment)
		return !loan.PeriodicPayment.Equal(before)
	}
	overpay()
	requireOwed(t, loan, num(4_993_000_006_525_681, 0), num(4_992_999_999_993_425, 0), num(653_224, 0))

	applied := 1
	for overpay() {
		applied++
	}
	if applied != 158 {
		t.Errorf("overpayments applied: got %d, want 158", applied)
	}
	owed := ConstructLoanState(loan.TotalValueOutstanding, loan.PrincipalOutstanding, loan.ManagementFeeOutstanding)
	eq(t, "interest", owed.InterestDue, num(29_327, 0))
	eq(t, "fee", owed.ManagementFeeDue, num(3_162, 0))
	eq(t, "PeriodicPayment", loan.PeriodicPayment, num(2_335_280_752_950_458_241, -6))
	for loan.PaymentRemaining > 0 {
		terms.pay(t, withV12, loan, terms.instalment(loan), PaymentRegular)
	}
	requirePaidOff(t, loan)
}

func TestLoanCarryingAUnitBeforeTheFix(t *testing.T) {
	terms := loanTerms{asset: iou, principal: num(1_234_567_890_123, -2), interestRate: 100_000, interval: month, payments: 12, feeRate: 1_000, scale: -5}
	for name, extra := range map[string]N{"instalments only": num(0, 0), "with an overpayment": num(1_234_567, -2)} {
		t.Run(name, func(t *testing.T) {
			loan := terms.open(t, withoutV12)
			excess := func() N {
				instalment := roundPeriodicPayment(terms.asset, loan.PeriodicPayment, loan.LoanScale)
				return loan.TotalValueOutstanding.Sub(instalment.Mul(numU(loan.PaymentRemaining)))
			}
			for range 10 {
				terms.pay(t, withoutV12, loan, terms.instalment(loan), PaymentRegular)
			}
			eq(t, "excess before", excess(), num(1, -5))

			terms.pay(t, withV12, loan, terms.instalment(loan).Add(extra), PaymentOverpayment)
			eq(t, "excess after", excess(), num(1, -5))
			short := loan.TotalValueOutstanding.Sub(num(1, -5))
			if _, result := LoanMakePayment(withV12, terms.asset, loan.StartDate, loan, terms.feeRate, short, PaymentRegular); result != ter.TecINSUFFICIENT_PAYMENT {
				t.Fatalf("one unit short: got %s, want tecINSUFFICIENT_PAYMENT", result)
			}
			terms.pay(t, withV12, loan, loan.TotalValueOutstanding, PaymentRegular)
			requirePaidOff(t, loan)
		})
	}
}

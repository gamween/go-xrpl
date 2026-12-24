package lmath

import (
	"fmt"
	"math"
	"math/rand/v2"
	"testing"

	"github.com/LeJamon/go-xrpl/internal/ledger/state"
	"github.com/LeJamon/go-xrpl/internal/tx/ter"
	"github.com/LeJamon/go-xrpl/protocol"
)

const year = protocol.SecondsInYear

var (
	iou, mpt = Asset{}, Asset{Integral: true}

	withoutV12 = Rules{FixCleanup3_1_3: true, FixCleanup3_2_0: true, FixCleanup3_4_0: true}
	withV12    = Rules{FixCleanup3_1_3: true, FixCleanup3_2_0: true, FixCleanup3_4_0: true, FixLendingProtocolV1_2: true}
)

type loanTerms struct {
	asset           Asset
	principal       N
	interestRate    uint32
	interval        uint32
	payments        uint32
	feeRate         uint32
	scale           int
	overpaymentRate uint32
	overpaymentFee  uint32
}

func (l loanTerms) String() string {
	return fmt.Sprintf("%s at %d every %d s, %d payments, fee %d, scale %d", l.principal, l.interestRate, l.interval, l.payments, l.feeRate, l.scale)
}

func (l loanTerms) periodicRate() N { return LoanPeriodicRate(l.interestRate, l.interval) }

func (l loanTerms) tryOpen(rules Rules) (*LoanAccount, ter.Result) {
	props := ComputeLoanProperties(rules, l.asset, l.principal, l.interestRate, l.interval, l.payments, l.feeRate, l.scale)
	if result := CheckLoanGuards(l.asset, l.principal, l.interestRate != 0, l.payments, props); result != ter.TesSUCCESS {
		return nil, result
	}
	return &LoanAccount{
		PrincipalOutstanding:     props.LoanState.PrincipalOutstanding,
		TotalValueOutstanding:    props.LoanState.ValueOutstanding,
		ManagementFeeOutstanding: props.LoanState.ManagementFeeDue,
		PeriodicPayment:          props.PeriodicPayment,
		PaymentRemaining:         l.payments,
		StartDate:                1,
		NextPaymentDueDate:       1 + l.interval,
		PaymentInterval:          l.interval,
		LoanScale:                props.LoanScale,
		InterestRate:             l.interestRate,
		OverpaymentInterestRate:  l.overpaymentRate,
		OverpaymentFee:           l.overpaymentFee,
		LoanServiceFee:           num(0, 0),
		LatePaymentFee:           num(0, 0),
		ClosePaymentFee:          num(0, 0),
		HasOverpaymentFlag:       true,
	}, ter.TesSUCCESS
}

func (l loanTerms) open(t *testing.T, rules Rules) *LoanAccount {
	t.Helper()
	loan, result := l.tryOpen(rules)
	if result != ter.TesSUCCESS {
		t.Fatalf("loan of %s: got %s, want tesSUCCESS", l, result)
	}
	return loan
}

func (l loanTerms) instalment(loan *LoanAccount) N {
	if loan.PaymentRemaining == 1 {
		return loan.TotalValueOutstanding
	}
	return roundPeriodicPayment(l.asset, loan.PeriodicPayment, loan.LoanScale)
}

func (l loanTerms) paymentsLeftValue(loan *LoanAccount) N {
	mode := state.RoundUpward
	if l.interestRate == 0 {
		mode = state.RoundToNearest
	}
	return roundToAsset(l.asset, loan.PeriodicPayment.MulRounded(numU(loan.PaymentRemaining), mode), loan.LoanScale, mode)
}

func (l loanTerms) pay(t *testing.T, rules Rules, loan *LoanAccount, amount N, paymentType LoanPaymentType) LoanPaymentParts {
	t.Helper()
	parts, result := LoanMakePayment(rules, l.asset, loan.StartDate, loan, l.feeRate, amount, paymentType)
	if result != ter.TesSUCCESS {
		t.Fatalf("payment of %s with %d left: got %s, want tesSUCCESS", amount, loan.PaymentRemaining, result)
	}
	return parts
}

func requireOwed(t *testing.T, loan *LoanAccount, value, principal, fee N) {
	t.Helper()
	eq(t, "TotalValueOutstanding", loan.TotalValueOutstanding, value)
	eq(t, "PrincipalOutstanding", loan.PrincipalOutstanding, principal)
	eq(t, "ManagementFeeOutstanding", loan.ManagementFeeOutstanding, fee)
}

func requirePaidOff(t *testing.T, loan *LoanAccount) {
	t.Helper()
	if loan.PaymentRemaining != 0 {
		t.Fatalf("PaymentRemaining: got %d, want 0", loan.PaymentRemaining)
	}
	requireOwed(t, loan, num(0, 0), num(0, 0), num(0, 0))
}

func requireValidSchedule(t *testing.T, terms loanTerms, loan *LoanAccount) {
	t.Helper()
	instalment := roundPeriodicPayment(terms.asset, loan.PeriodicPayment, loan.LoanScale)
	for loan.PaymentRemaining > 0 {
		remaining := loan.PaymentRemaining
		parts := computePaymentComponents(withV12, terms.asset, loan.LoanScale, loan.TotalValueOutstanding, loan.PrincipalOutstanding,
			loan.ManagementFeeOutstanding, loan.PeriodicPayment, terms.periodicRate(), remaining, terms.feeRate)
		if parts.TrackedPrincipalDelta.Signum() < 0 || parts.TrackedManagementFeeDelta.Signum() < 0 ||
			parts.TrackedInterestPart().Signum() < 0 || parts.TrackedValueDelta.Signum() <= 0 {
			t.Fatalf("%s, %d left: invalid parts %+v", terms, remaining, parts)
		}
		if remaining > 1 && parts.TrackedValueDelta.Cmp(instalment) > 0 {
			t.Fatalf("%s, %d left: paid %s, want at most %s", terms, remaining, parts.TrackedValueDelta, instalment)
		}
		if final := parts.SpecialCase == SpecialFinal; final != (remaining == 1) {
			t.Fatalf("%s, %d left: got final payment %t", terms, remaining, final)
		}
		doPayment(newExtended(parts, num(0, 0), num(0, 0)), loan)
		if remaining > 1 && loan.PrincipalOutstanding.Signum() <= 0 {
			t.Fatalf("%s, %d left: no principal for the last payment", terms, loan.PaymentRemaining)
		}
	}
	requirePaidOff(t, loan)
}

func randomLoans(random *rand.Rand, count int) []loanTerms {
	upTo := func(low, high uint32) uint32 { return low + random.Uint32N(high-low+1)>>random.IntN(17) }
	loans := make([]loanTerms, 0, count)
	for len(loans) < count {
		digits := 1 + random.IntN(16)
		limit := int64(1)
		for range digits {
			limit *= 10
		}
		terms := loanTerms{
			principal:    num(1+random.Int64N(limit), random.IntN(15)-digits),
			interestRate: upTo(1, 100_000),
			interval:     upTo(60, 400*86_400),
			payments:     upTo(2, 1_500),
			feeRate:      uint32(random.IntN(4)) * 1_000,
			scale:        -random.IntN(10),
		}
		if uint64(terms.interval)*uint64(terms.payments) <= 4_000_000_000 {
			loans = append(loans, terms)
		}
	}
	return loans
}

func dustLoans(random *rand.Rand, count int) []loanTerms {
	loans := make([]loanTerms, 0, count)
	for len(loans) < count {
		payments := uint32(2 + random.IntN(39))
		terms := loanTerms{
			principal:    num(1+random.Int64N(int64(payments)), 0),
			interestRate: 1 + random.Uint32N(100_000)>>random.IntN(17),
			interval:     year,
			payments:     payments,
			feeRate:      uint32(1+random.IntN(10)) * 1_000,
		}
		loan, result := terms.tryOpen(withV12)
		if result == ter.TesSUCCESS && loan.LoanScale == 0 && terms.instalment(loan).Equal(num(1, 0)) {
			loans = append(loans, terms)
		}
	}
	return loans
}

func randomPrincipals(random *rand.Rand, count int) []loanTerms {
	loans := make([]loanTerms, count)
	for i := range loans {
		loans[i] = loanTerms{asset: mpt, principal: num(1+random.Int64()>>random.IntN(63), 0)}
	}
	return loans
}

func TestEveryInstalmentOfAnAcceptedLoanIsValid(t *testing.T) {
	random := rand.New(rand.NewPCG(20_260_911, 1))
	loans := append([]loanTerms{
		{principal: num(519_846_137_986, -2), interestRate: 60, interval: 60, payments: 30, scale: -2},
		{principal: num(519_846_137_986, -2), interestRate: 6, interval: 60, payments: 30, feeRate: 1_000, scale: -2},
		{principal: num(1_000_000, 0), interestRate: 1, interval: 86_400, payments: 3_650, feeRate: 100},
		{principal: num(1_000_000, 0), interestRate: 100_000, interval: 60, payments: 500, feeRate: 10_000, scale: -4},
	}, randomLoans(random, 120)...)
	loans = append(loans, dustLoans(random, 60)...)

	accepted := 0
	for _, terms := range loans {
		for _, createdUnder := range []Rules{withV12, withoutV12} {
			if loan, result := terms.tryOpen(createdUnder); result == ter.TesSUCCESS {
				requireValidSchedule(t, terms, loan)
				accepted++
			}
		}
	}
	if accepted <= len(loans) {
		t.Fatalf("accepted %d of %d loans, want more than half", accepted, 2*len(loans))
	}
}

func TestInstalmentsFollowTheRoundedSchedule(t *testing.T) {
	for _, tc := range []struct {
		name  string
		terms loanTerms
	}{
		{"last payment needs a unit", loanTerms{asset: iou, principal: num(190_623, -3), interestRate: 12_000, interval: month, payments: 36, feeRate: 100, scale: -8}},
		{"default scale", loanTerms{asset: iou, principal: num(100_000, 0), interestRate: 10_000, interval: month, payments: 24, feeRate: 100, scale: -6}},
		{"PeriodicPayment below one unit", loanTerms{asset: iou, principal: num(6, 0), interestRate: 14_500, interval: year, payments: 16}},
		{"PeriodicPayment of 1.6 units", loanTerms{asset: iou, principal: num(4, 0), interestRate: 32_000, interval: 120 * 86_400, payments: 3}},
		{"small loan at 100%", loanTerms{asset: iou, principal: num(1_000, 0), interestRate: 100_000, interval: month, payments: 36}},
		{"16 digits", loanTerms{asset: iou, principal: num(1_234_567_890_123, -2), interestRate: 7_500, interval: month, payments: 60, feeRate: 1_000, scale: -2}},
		{"MPT", loanTerms{asset: mpt, principal: num(1_000_003, 0), interestRate: 9_000, interval: month, payments: 12, feeRate: 2_500}},
		{"MPT near its maximum", loanTerms{asset: mpt, principal: num(3_000_000_000_000_000_003, 0), interestRate: 10_000, interval: month, payments: 12, feeRate: 1_000}},
		{"zero interest", loanTerms{asset: iou, principal: num(1_001, 0), interval: month, payments: 6}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, everyOtherLate := range []bool{false, true} {
				loan := tc.terms.open(t, withV12)
				loan.LateInterestRate = 50_000
				eq(t, "value of the new loan", loan.TotalValueOutstanding, tc.terms.paymentsLeftValue(loan))
				for loan.PaymentRemaining > 0 {
					now, amount, paymentType := loan.NextPaymentDueDate, tc.terms.instalment(loan), PaymentRegular
					if everyOtherLate && loan.PaymentRemaining%2 == 1 {
						now, amount, paymentType = now+20, amount.Mul(num(2, 0)), PaymentLate
					}
					if _, result := LoanMakePayment(withV12, tc.terms.asset, now, loan, tc.terms.feeRate, amount, paymentType); result != ter.TesSUCCESS {
						t.Fatalf("payment with %d left, late %t: got %s, want tesSUCCESS", loan.PaymentRemaining, everyOtherLate, result)
					}
					eq(t, fmt.Sprintf("value with %d left", loan.PaymentRemaining), loan.TotalValueOutstanding, tc.terms.paymentsLeftValue(loan))
				}
				requirePaidOff(t, loan)
			}
		})
	}
}

func TestLastInstalmentIsThePeriodicPayment(t *testing.T) {
	for _, tc := range []struct {
		terms               loanTerms
		withFix, withoutFix N
	}{
		{loanTerms{principal: num(2_481_283, -2), interestRate: 56_075, interval: 19_800, payments: 5, feeRate: 6_113, scale: -2}, num(496_781, -2), num(496_782, -2)},
		{loanTerms{principal: num(3_746_914, -2), interestRate: 22_892, interval: 35_498, payments: 6, feeRate: 8_049, scale: -2}, num(625_049, -2), num(625_050, -2)},
		{loanTerms{principal: num(4_629_881, -2), interestRate: 43_181, interval: 213_804, payments: 4, feeRate: 5_312, scale: -2}, num(1_165_954, -2), num(1_165_955, -2)},
	} {
		t.Run(tc.terms.String(), func(t *testing.T) {
			for _, run := range []struct {
				name  string
				rules Rules
				want  N
			}{
				{"with fixLendingProtocolV1_2", withV12, tc.withFix},
				{"without fixLendingProtocolV1_2", withoutV12, tc.withoutFix},
			} {
				t.Run(run.name, func(t *testing.T) {
					loan := tc.terms.open(t, run.rules)
					instalment := tc.terms.instalment(loan)
					eq(t, "instalment", instalment, tc.withFix)
					for loan.PaymentRemaining > 1 {
						tc.terms.pay(t, run.rules, loan, instalment, PaymentRegular)
					}
					eq(t, "last instalment", loan.TotalValueOutstanding, run.want)
					tc.terms.pay(t, run.rules, loan, loan.TotalValueOutstanding, PaymentRegular)
					requirePaidOff(t, loan)
				})
			}
		})
	}
}

func TestPrincipalPartIsCappedByTheInstalment(t *testing.T) {
	terms := loanTerms{asset: iou, principal: num(100_000, 0), interestRate: 5_000, interval: 30 * 86_400, payments: 12}
	split := func(ahead int64) PaymentComponents {
		loan := terms.open(t, withV12)
		return computePaymentComponents(withV12, terms.asset, loan.LoanScale, loan.TotalValueOutstanding.Add(num(ahead, 0)),
			loan.PrincipalOutstanding.Add(num(ahead, 0)), num(0, 0), loan.PeriodicPayment, terms.periodicRate(), terms.payments, 0)
	}
	instalment := terms.instalment(terms.open(t, withV12))

	onSchedule := split(0)
	eq(t, "value on schedule", onSchedule.TrackedValueDelta, instalment)
	if !gtZero(onSchedule.TrackedPrincipalDelta) || !gtZero(onSchedule.TrackedInterestPart()) {
		t.Fatalf("on schedule: got %+v, want principal and interest", onSchedule)
	}

	capped := split(1_000)
	eq(t, "value", capped.TrackedValueDelta, instalment)
	eq(t, "principal", capped.TrackedPrincipalDelta, instalment)
	eq(t, "interest", capped.TrackedInterestPart(), num(0, 0))
}

func TestManagementFeeLeftRoundsUp(t *testing.T) {
	terms := loanTerms{asset: iou, principal: num(6, 0), interestRate: 14_500, interval: year, payments: 16, feeRate: 10_000}

	t.Run("on a fine scale", func(t *testing.T) {
		terms := terms
		terms.scale = -9
		loan := terms.open(t, withV12)
		var fees []N
		for loan.PaymentRemaining > 0 {
			fees = append(fees, terms.pay(t, withV12, loan, terms.instalment(loan), PaymentRegular).FeePaid)
		}
		eq(t, "first fee", fees[0], num(86_999_999, -9))
		eq(t, "last fee", fees[len(fees)-1], num(12_443_223, -9))
		requirePaidOff(t, loan)
	})

	t.Run("while principal is left for the last instalment", func(t *testing.T) {
		loan := terms.open(t, withV12)
		eq(t, "value", loan.TotalValueOutstanding, num(16, 0))
		for loan.PaymentRemaining > 2 {
			terms.pay(t, withV12, loan, num(1, 0), PaymentRegular)
			eq(t, "value", loan.TotalValueOutstanding, numU(loan.PaymentRemaining))
		}
		requireOwed(t, loan, num(2, 0), num(1, 0), num(1, 0))

		fee := terms.pay(t, withV12, loan, num(1, 0), PaymentRegular)
		eq(t, "fee", fee.FeePaid, num(1, 0))
		requireOwed(t, loan, num(1, 0), num(1, 0), num(0, 0))

		terms.pay(t, withV12, loan, num(1, 0), PaymentRegular)
		requirePaidOff(t, loan)
	})
}

func TestManagementFeeRateDoesNotHoldPrincipalBack(t *testing.T) {
	feeFree := loanTerms{asset: Asset{Integral: true, Native: true}, principal: num(1_333, 0), interestRate: 150, interval: year, payments: 20}
	withFee := feeFree
	withFee.feeRate = 10_000
	a, b := feeFree.open(t, withV12), withFee.open(t, withV12)
	scheduledFee := b.ManagementFeeOutstanding

	paidFee := num(0, 0)
	for instalment := 1; b.PaymentRemaining > 0; instalment++ {
		feeFree.pay(t, withV12, a, feeFree.instalment(a), PaymentRegular)
		principalBefore := b.PrincipalOutstanding
		parts := withFee.pay(t, withV12, b, withFee.instalment(b), PaymentRegular)
		paidFee = paidFee.Add(parts.FeePaid)

		eq(t, "value", b.TotalValueOutstanding, a.TotalValueOutstanding)
		if b.PrincipalOutstanding.Cmp(a.PrincipalOutstanding) > 0 {
			t.Fatalf("instalment %d: got principal %s, want at most %s", instalment, b.PrincipalOutstanding, a.PrincipalOutstanding)
		}
		switch instalment {
		case 7:
			eq(t, "principal left", b.PrincipalOutstanding, num(871, 0))
			eq(t, "principal paid", principalBefore.Sub(b.PrincipalOutstanding), num(67, 0))
			eq(t, "fee paid", parts.FeePaid, num(0, 0))
			eq(t, "fee left", b.ManagementFeeOutstanding, num(2, 0))
		case 8:
			eq(t, "fee paid", parts.FeePaid, num(1, 0))
			eq(t, "fee left", b.ManagementFeeOutstanding, num(1, 0))
		}
	}
	eq(t, "fee paid over the schedule", paidFee, scheduledFee)
	requirePaidOff(t, b)
}

func TestInstalmentIsNotBelowThePeriodicPaymentRoundedDown(t *testing.T) {
	terms := loanTerms{asset: iou, principal: num(1_234_567_890_123, -2), interestRate: 7_500, interval: month, payments: 60, feeRate: 1_000, scale: -5}
	for _, tc := range []struct {
		name  string
		rules Rules
		want  N
	}{
		{"with fixLendingProtocolV1_2", withV12, num(24_677_978_511_038, -5)},
		{"without fixLendingProtocolV1_2", withoutV12, num(24_677_978_511_037, -5)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			loan := terms.open(t, tc.rules)
			eq(t, "PeriodicPayment rounded down", roundToAsset(iou, loan.PeriodicPayment, -5, state.RoundDownward), num(24_677_978_511_038, -5))
			terms.pay(t, tc.rules, loan, terms.instalment(loan), PaymentRegular)
			before := loan.TotalValueOutstanding
			terms.pay(t, tc.rules, loan, terms.instalment(loan), PaymentRegular)
			eq(t, "second instalment", before.Sub(loan.TotalValueOutstanding), tc.want)
		})
	}
}

func TestZeroRateLoanIsWorthItsPrincipal(t *testing.T) {
	xrp := Asset{Integral: true, Native: true}
	loans := append([]loanTerms{
		{asset: mpt, principal: num(907_570_483_007_799_151, 0)},
		{asset: mpt, principal: num(3_540_366_499_464_081_913, 0)},
		{asset: mpt, principal: num(1, 0)},
		{asset: mpt, principal: num(10, 0)},
		{asset: mpt, principal: num(999_999_999_999_999_999, 0)},
		{asset: mpt, principal: num(1_000_000_000_000_000_000, 0)},
		{asset: mpt, principal: num(1_000_000_000_000_000_001, 0)},
		{asset: mpt, principal: num(9_223_372_036_854_775_800, 0)},
		{asset: mpt, principal: num(9_223_372_036_854_775_806, 0)},
		{asset: mpt, principal: num(9_223_372_036_854_775_807, 0)},
		{asset: xrp, principal: num(1, 0)},
		{asset: xrp, principal: num(99_999_999_999_999_999, 0)},
		{asset: xrp, principal: num(100_000_000_000_000_000, 0)},
		{asset: iou, principal: num(1, -6), scale: -6},
		{asset: iou, principal: num(9_999_999_999_999_999, -6), scale: -6},
		{asset: iou, principal: num(1_000_000_000_000_001, -6), scale: -6},
		{asset: iou, principal: num(9_999_999_999_999_999, 80), scale: -6},
	}, randomPrincipals(rand.New(rand.NewPCG(20_260_911, 2)), 200)...)

	accepted := 0
	for _, terms := range loans {
		terms.interval, terms.feeRate = 60, 1_000
		for _, payments := range []uint32{1, 2, 3, 7, 30, 97, 1_000, 1_500} {
			terms.payments = payments
			loan, result := terms.tryOpen(withV12)
			switch result {
			case ter.TesSUCCESS:
				requireOwed(t, loan, terms.principal, terms.principal, num(0, 0))
				requireValidSchedule(t, terms, loan)
				accepted++
			case ter.TecPRECISION_LOSS:
			default:
				t.Fatalf("%s: got %s, want tesSUCCESS or tecPRECISION_LOSS", terms, result)
			}
		}
	}
	if refused := len(loans)*8 - accepted; accepted <= refused {
		t.Fatalf("accepted %d loans and refused %d", accepted, refused)
	}
}

func TestScheduledValue(t *testing.T) {
	for _, tc := range []struct {
		name               string
		asset              Asset
		periodic           N
		payments           uint32
		scale              int
		want, wantZeroRate N
	}{
		{"no payments left", iou, num(1_234_567, -6), 0, 0, num(0, 0), num(0, 0)},
		{"one unit", iou, num(1, -2), 1, -2, num(1, -2), num(1, -2)},
		{"one payment", iou, num(1_234_567_891, -9), 1, -2, num(124, -2), num(123, -2)},
		{"three payments", iou, num(1_234_567_891, -9), 3, -2, num(371, -2), num(370, -2)},
		{"three MPT payments", mpt, num(101, -1), 3, 0, num(31, 0), num(30, 0)},
		{"exact multiple", iou, num(25, -1), 2, 0, num(5, 0), num(5, 0)},
		{"tie to an even unit below", mpt, num(25, -1), 1, 0, num(3, 0), num(2, 0)},
		{"tie to an even unit above", mpt, num(25, -1), 3, 0, num(8, 0), num(8, 0)},
		{"largest MPT amount", mpt, num(1_317_624_576_693_539_401, 0), 7, 0, num(math.MaxInt64, 0), num(math.MaxInt64, 0)},
		{"sixteen digits", iou, num(9_999_999_999_999_990, -3), 1, -2, num(999_999_999_999_999, -2), num(999_999_999_999_999, -2)},
		{"rounded up to a power of ten", iou, num(9_999_999_999_999_999, -3), 1, -2, num(1, 13), num(1, 13)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			eq(t, "with interest", scheduledValue(tc.asset, tc.periodic, num(1, -3), tc.payments, tc.scale), tc.want)
			eq(t, "without interest", scheduledValue(tc.asset, tc.periodic, num(0, 0), tc.payments, tc.scale), tc.wantZeroRate)
		})
	}
}

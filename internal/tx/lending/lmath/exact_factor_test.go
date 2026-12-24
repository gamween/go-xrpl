package lmath

import (
	"fmt"
	"math/big"
	"slices"
	"strings"
	"testing"

	"github.com/LeJamon/go-xrpl/internal/ledger/state"
)

const maxPeriodCount = (1<<32 - 1) / 60

var largeScales = []state.MantissaScale{
	state.MantissaScaleLargeLegacy, state.MantissaScaleLarge320, state.MantissaScaleLarge330,
}

type factorInput struct {
	rate  N
	count uint32
}

func (in factorInput) String() string { return fmt.Sprintf("r=%s n=%d", in.rate, in.count) }

func referencePowerMinusOne(in factorInput) N {
	const fractionBits, decimals = 640, 500
	pow := func(n int) *big.Int { return new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(n)), nil) }
	one := new(big.Int).Lsh(big.NewInt(1), fractionBits)

	base := new(big.Int).Lsh(big.NewInt(in.rate.Mantissa()), fractionBits)
	if exponent := in.rate.Exponent(); exponent >= 0 {
		base.Mul(base, pow(exponent))
	} else {
		base.Quo(base, pow(-exponent))
	}
	base.Add(base, one)
	result := new(big.Int).Set(one)
	for n := in.count; n != 0; n >>= 1 {
		if n&1 == 1 {
			result.Rsh(result.Mul(result, base), fractionBits)
		}
		base.Rsh(base.Mul(base, base), fractionBits)
	}
	result.Sub(result, one)

	digits := result.Rsh(result.Mul(result, pow(decimals)), fractionBits).String()
	exponent := len(digits) - 19 - decimals
	leading, _ := new(big.Int).SetString(digits[:19], 10)
	switch above := leading.Sub(leading, big.NewInt(9223372036854775807)); {
	case above.Sign() < 0:
		return numLike(in.rate, roundDigits(digits, 19), exponent)
	case above.Cmp(big.NewInt(3)) >= 0:
		return numLike(in.rate, roundDigits(digits, 18), exponent+1)
	case above.Int64() == 2 || above.Int64() == 1 && digits[19] >= '5':
		return numLike(in.rate, 922337203685477581, exponent+1)
	default:
		return numLike(in.rate, 9223372036854775807, exponent)
	}
}

func roundDigits(digits string, keep int) int64 {
	kept, _ := new(big.Int).SetString(digits[:keep], 10)
	rest := digits[keep:]
	tie := rest[0] == '5' && strings.Trim(rest[1:], "0") == ""
	if rest[0] >= '5' && (!tie || kept.Bit(0) == 1) {
		kept.Add(kept, big.NewInt(1))
	}
	return kept.Int64()
}

func requireExactFactor(t *testing.T, inputs ...factorInput) {
	t.Helper()
	for _, in := range inputs {
		eq(t, in.String(), computePowerMinusOneExact(in.rate, in.count), referencePowerMinusOne(in))
	}
}

func rateOver(scale state.MantissaScale, interestRate, interval uint32) N {
	return loanPeriodicRateLike(NumScaled(0, 0, scale), interestRate, interval, state.RoundToNearest)
}

func sampleCounts() []uint32 {
	counts := []uint32{1, 2, 3, 4, 5, 6, 7, 10, 12, 30, 100, 360, 1200, maxPeriodCount}
	for bit := 3; bit < 32; bit++ {
		power := uint32(1) << bit
		counts = append(counts, power-1, power, power+1)
	}
	slices.Sort(counts)
	return slices.Compact(counts)
}

func TestExactPowerMinusOneIsNearestToTheExactValue(t *testing.T) {
	var rates []N
	for exponent := -15; exponent <= -1; exponent++ {
		for _, mantissa := range []int64{1, 2, 3, 5, 7} {
			rates = append(rates, num(mantissa, exponent))
		}
	}
	rates = append(rates,
		num(1, 0),
		LoanPeriodicRate(6, 60),
		LoanPeriodicRate(60, 60),
		LoanPeriodicRate(100_000, 60),
		LoanPeriodicRate(5_000, 30*24*3600),
		LoanPeriodicRate(12_000, 24*3600),
		num(1234567890123456789, -22),
	)

	cases := 0
	for _, rate := range rates {
		for _, count := range sampleCounts() {
			if rate.Mul(numU(count)).Cmp(num(137, 0)) > 0 {
				continue
			}
			cases++
			requireExactFactor(t, factorInput{rate, count})
		}
	}
	if cases <= 1000 {
		t.Fatalf("compared %d cases, want more than 1000", cases)
	}
}

func TestExactPowerMinusOneKnownValues(t *testing.T) {
	const digits19 = 1234567890123456789
	for _, tc := range []struct {
		name  string
		rate  N
		count uint32
		want  N
	}{
		{"zero rate and count", num(0, 0), 0, num(0, 0)},
		{"zero rate", num(0, 0), 100, num(0, 0)},
		{"zero count", num(5, -2), 0, num(0, 0)},
		{"count one, small rate", num(1, -15), 1, num(1, -15)},
		{"count one", num(5, -2), 1, num(5, -2)},
		{"count one, rate one", num(1, 0), 1, num(1, 0)},
		{"count one, 19 digits", num(digits19, -22), 1, num(digits19, -22)},
		{"2^2 - 1", num(1, 0), 2, num(3, 0)},
		{"2^10 - 1", num(1, 0), 10, num(1023, 0)},
		{"2^62 - 1", num(1, 0), 62, num(4611686018427387903, 0)},
		{"2^63 - 1", num(1, 0), 63, num(9223372036854775807, 0)},
		{"1.05^3 - 1", num(5, -2), 3, num(157625, -6)},

		{"largest mantissa + 0.5", num(6148914691236517205, -60), 15, num(9223372036854775807, -59)},
		{"largest mantissa + 1", num(4611686018427387904, -60), 2, num(9223372036854775807, -60)},
		{"largest mantissa + 1.4", num(7686143364045646507, -60), 12, num(9223372036854775807, -59)},
		{"largest mantissa + 1.6", num(3506985565344021220, -60), 263, num(922337203685477581, -57)},
		{"largest mantissa + 2", num(3074457345618258603, -60), 3, num(922337203685477581, -59)},
		{"largest mantissa + 3", num(4611686018427387905, -60), 2, num(922337203685477581, -59)},
		{"18-digit tie", num(1844674407370955165, -60), 5, num(922337203685477583, -59)},

		{"tiny rate, tie broken upward", num(2000000000000000001, -48), 5, num(1000000000000000001, -47)},
		{"smallest exponent, count 2", num(digits19, -32768), 2, num(2*digits19, -32768)},
		{"smallest exponent, count 7", num(digits19, -32768), 7, num(7*digits19, -32768)},
		{"near the smallest exponent", num(digits19, -32758), 7, num(7*digits19, -32758)},
		{"exponent -10000", num(digits19, -10000), 7, num(7*digits19, -10000)},
		{"exponent -30000, largest count", num(digits19, -30000), maxPeriodCount, num(8837381155031470115, -29993)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			eq(t, "power minus one", computePowerMinusOneExact(tc.rate, tc.count), tc.want)
		})
	}
}

func TestExactPowerMinusOneTinyRates(t *testing.T) {
	for exponent := -45; exponent <= -20; exponent++ {
		for _, rate := range []N{
			num(1, exponent), num(3, exponent), num(7, exponent),
			num(1234567890123456789, exponent-18), num(2000000000000000001, exponent-18),
		} {
			for _, count := range []uint32{2, 3, 5, 1000, maxPeriodCount} {
				requireExactFactor(t, factorInput{rate, count})
			}
		}
	}
}

func TestExactPowerMinusOneLargeRates(t *testing.T) {
	longest := LoanPeriodicRate(100_000, 1<<32-1)
	if longest.Cmp(num(136, 0)) <= 0 || longest.Cmp(num(137, 0)) >= 0 {
		t.Fatalf("longest rate = %s, want between 136 and 137", longest)
	}
	requireExactFactor(t,
		factorInput{longest, 1},
		factorInput{longest.Div(num(2, 0)), 2},
		factorInput{longest.Div(num(3, 0)), 3},
		factorInput{longest.Div(num(7, 0)), 7},
		factorInput{num(68, 0), 2},
		factorInput{num(137, 0), 1},
		factorInput{num(2, 0), 60},
		factorInput{num(1, -1), 1369},
		factorInput{num(1234567890123456789, -17), 11},

		factorInput{num(1, -5), 100_000_000},
		factorInput{num(1, -5), 1_000_000_000},
		factorInput{num(1, -5), 4_000_000_000},
		factorInput{num(1, -5), 1<<32 - 1},
		factorInput{num(17, -6), 1<<32 - 1},
		factorInput{num(1, 0), 1000},
		factorInput{num(1, 0), 74_000},
		factorInput{num(1, 3), 75},
		factorInput{num(5000, 0), 15},
		factorInput{num(1234567890123456789, -22), 1_000_000},
	)
}

func TestExactPowerMinusOnePanicsPastTheNumberRange(t *testing.T) {
	const want = "XRPLNumber: payment factor overflow"
	for _, in := range []factorInput{{num(1, 0), 100_000}, {num(1, 3), 76}, {num(1, 1000), 1}} {
		t.Run(in.String(), func(t *testing.T) {
			defer func() {
				if got := recover(); got != want {
					t.Errorf("panic = %v, want %q", got, want)
				}
			}()
			computePowerMinusOneExact(in.rate, in.count)
		})
	}
}

func TestExactPowerMinusOneOnEveryMantissaScale(t *testing.T) {
	inputs := func(scale state.MantissaScale) []factorInput {
		var selected []factorInput
		index := 0
		for _, rate := range []N{
			NumScaled(1, -15, scale),
			NumScaled(7, -9, scale),
			rateOver(scale, 60, 60),
			rateOver(scale, 100_000, 60),
			rateOver(scale, 12_000, 24*3600),
			NumScaled(1234567890123456789, -22, scale),
			NumScaled(1, 0, scale),
		} {
			for _, count := range sampleCounts() {
				if rate.Mul(numULike(rate, count)).Cmp(NumScaled(137, 0, scale)) > 0 {
					continue
				}
				if index%5 == 0 {
					selected = append(selected, factorInput{rate, count})
				}
				index++
			}
		}
		return selected
	}

	for _, scale := range largeScales {
		selected := inputs(scale)
		if len(selected) <= 100 {
			t.Fatalf("scale %d: compared %d cases, want more than 100", scale, len(selected))
		}
		requireExactFactor(t, selected...)
	}
	for _, in := range inputs(state.MantissaScaleSmall) {
		small := computePowerMinusOneExact(in.rate, in.count)
		wide := computePowerMinusOneExact(num(in.rate.Mantissa(), in.rate.Exponent()), in.count)
		difference := num(small.Mantissa(), small.Exponent()).Sub(wide)
		if isNeg(difference) {
			difference = difference.Negate()
		}
		if difference.Cmp(wide.Mul(num(2, -15))) > 0 {
			t.Errorf("%s: 16 digits %s, 19 digits %s", in, small, wide)
		}
	}
}

func TestPaymentFactorFollowsTheAmendments(t *testing.T) {
	fromPower := func(rate, powerMinusOne N) N {
		return rate.Mul(oneN().Add(powerMinusOne)).Div(powerMinusOne)
	}
	closedForm := func(rate N, count uint32) N {
		raised := computeRaisedRate(rate, count)
		return rate.Mul(raised).Div(raised.Sub(oneN()))
	}
	minute, monthly, daily := LoanPeriodicRate(60, 60), LoanPeriodicRate(5000, month), LoanPeriodicRate(1, 86400)
	exactMinute := fromPower(minute, referencePowerMinusOne(factorInput{minute, 30}))
	hybridMinute := fromPower(minute, computePowerMinusOneHybrid(minute, 30))
	if hybridMinute.Equal(exactMinute) {
		t.Fatal("the hybrid factor is exact, want a loan whose factor the amendment changes")
	}

	for _, tc := range []struct {
		name  string
		rules Rules
		rate  N
		count uint32
		want  N
	}{
		{"fixCleanup3_2_0, minute", Rules{FixCleanup3_2_0: true}, minute, 30, hybridMinute},
		{"fixCleanup3_2_0, month", Rules{FixCleanup3_2_0: true}, monthly, 12, fromPower(monthly, computePowerMinusOneHybrid(monthly, 12))},
		{"both, minute", Rules{FixCleanup3_2_0: true, FixLendingProtocolV1_2: true}, minute, 30, exactMinute},
		{"fixLendingProtocolV1_2 alone, minute", Rules{FixLendingProtocolV1_2: true}, minute, 30, closedForm(minute, 30)},
		{"fixLendingProtocolV1_2 alone, month", Rules{FixLendingProtocolV1_2: true}, monthly, 12, closedForm(monthly, 12)},
		{"fixLendingProtocolV1_2 alone, day", Rules{FixLendingProtocolV1_2: true}, daily, 3650, closedForm(daily, 3650)},
		{"zero rate", Rules{FixLendingProtocolV1_2: true}, num(0, 0), 4, num(25, -2)},
		{"zero count", Rules{FixLendingProtocolV1_2: true}, num(5, -2), 0, num(0, 0)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			eq(t, "factor", computePaymentFactor(tc.rules, tc.rate, tc.count), tc.want)
		})
	}
}

func TestExactPaymentFactorRoundTrip(t *testing.T) {
	rules := Rules{FixCleanup3_2_0: true, FixLendingProtocolV1_2: true}
	rate := LoanPeriodicRate(100_000, month)
	payment := loanPeriodicPayment(rules, num(1000, 0), rate, 3)
	eq(t, "periodic payment", payment, num(3895690663961232646, -16))
	eq(t, "principal", loanPrincipalFromPeriodicPayment(rules, payment, rate, 3), num(1000, 0))
}

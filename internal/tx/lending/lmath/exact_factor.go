package lmath

import (
	"math"
	"math/big"
	"math/bits"

	"github.com/LeJamon/go-xrpl/internal/ledger/state"
)

// Above maxMantissa a Number mantissa is a multiple of ten, the first being maxMantissaUp.
const (
	maxMantissa   = math.MaxInt64
	maxMantissaUp = maxMantissa + 3
)

// computePowerMinusOneExact returns (1 + r)^n - 1 rounded once, to the nearest Number.
func computePowerMinusOneExact(r N, n uint32) N {
	if n == 0 || r.Signum() <= 0 {
		return zeroLike(r)
	}
	// The result is below e^(r * n), which has to fit a Number.
	const maxRateTimesCount = 75_000
	rateTimesCount := r.Mul(numULike(r, n))
	if rateTimesCount.Cmp(numLike(r, maxRateTimesCount, 0)) > 0 {
		panic("XRPLNumber: payment factor overflow")
	}
	if n == 1 {
		return r
	}

	mantissa, exponent := big.NewInt(r.Mantissa()), r.Exponent()
	// For r * n below 2^-81 the result is n * r, with a tie broken upward.
	if log2Estimate(rateTimesCount) < -82 {
		scaled := mantissa.Mul(mantissa, big.NewInt(int64(n)*1000))
		nearest := fixedPointToNumber(scaled.Add(scaled, big.NewInt(1)), 0, r.MantissaScale())
		return numLike(r, nearest.Mantissa(), nearest.Exponent()+exponent-3)
	}

	// 125 significant bits of r, and one more for each bit of r * n above 2^8.
	const rateBits = 125
	extraBits := max(0, log2Estimate(rateTimesCount)-7)
	fractionBits := max(rateBits, rateBits+extraBits-log2Estimate(r))

	rate := mantissa.Lsh(mantissa, uint(fractionBits))
	if exponent >= 0 {
		rate.Mul(rate, pow10(exponent))
	} else {
		rate.Quo(rate, pow10(-exponent))
	}
	two := new(big.Int).Lsh(big.NewInt(2), uint(fractionBits))

	// f(m) = (1 + r)^m - 1 doubles as f(2m) = f(m) * (f(m) + 2), which cancels no digits.
	f := new(big.Int).Set(rate)
	product := new(big.Int)
	for bit := bits.Len32(n) - 2; bit >= 0; bit-- {
		product.Mul(f, product.Add(f, two))
		f.Rsh(product, uint(fractionBits))
		if n>>bit&1 == 1 {
			product.Rsh(product.Mul(f, rate), uint(fractionBits))
			f.Add(f, rate).Add(f, product)
		}
	}
	return fixedPointToNumber(f, fractionBits, r.MantissaScale())
}

// log2Estimate is at most 2 above and less than 1 below the logarithm of a positive n.
func log2Estimate(n N) int {
	return bits.Len64(uint64(n.Mantissa())) + n.Exponent()*332193/100000
}

// fixedPointToNumber rounds the positive value / 2^fractionBits to nearest, ties to even.
func fixedPointToNumber(value *big.Int, fractionBits int, scale state.MantissaScale) N {
	// The estimate starts below the smallest exponent that keeps the mantissa in range.
	exponent := (value.BitLen()-1-fractionBits)*30103/100000 - 19
	quotient, remainder, divisor := decimalQuotient(value, fractionBits, exponent)
	for !quotient.IsUint64() || quotient.Uint64() >= maxMantissaUp {
		exponent++
		quotient, remainder, divisor = decimalQuotient(value, fractionBits, exponent)
	}

	mantissa := quotient.Uint64()
	half := remainder.Lsh(remainder, 1).Cmp(divisor)
	switch {
	case mantissa >= maxMantissa:
		// The neighbors are maxMantissa and maxMantissaUp, their midpoint maxMantissa + 1.5.
		if mantissa > maxMantissa+1 || mantissa == maxMantissa+1 && half >= 0 {
			return NumScaled(maxMantissaUp/10, exponent+1, scale)
		}
		mantissa = maxMantissa
	case half > 0 || half == 0 && mantissa%2 == 1:
		mantissa++
	}
	return NumScaled(int64(mantissa), exponent, scale)
}

// decimalQuotient divides value / 2^fractionBits by 10^exponent.
func decimalQuotient(value *big.Int, fractionBits, exponent int) (quotient, remainder, divisor *big.Int) {
	divisor = new(big.Int).Lsh(big.NewInt(1), uint(fractionBits))
	if exponent >= 0 {
		divisor.Mul(divisor, pow10(exponent))
	} else {
		value = new(big.Int).Mul(value, pow10(-exponent))
	}
	quotient, remainder = new(big.Int).QuoRem(value, divisor, new(big.Int))
	return quotient, remainder, divisor
}

func pow10(n int) *big.Int {
	return new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(n)), nil)
}

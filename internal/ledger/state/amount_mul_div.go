package state

import (
	"math"
	"math/big"
)

const mulDivOverflow = "XRPLNumber: mulDiv overflow"

// MulDivToAmount returns a * b / c in prototype's asset, exact and rounded once to a multiple of 10^grid
// (MinExponent: the asset's own precision). It panics on a negative operand, a zero divisor or an out of range result.
func MulDivToAmount(a, b, c XRPLNumber, prototype Amount, mode RoundingMode, grid int) Amount {
	if a.Signum() < 0 || b.Signum() < 0 || c.Signum() < 0 {
		panic(mulDivOverflow)
	}
	if c.IsZero() {
		panic("XRPLNumber: divide by zero")
	}
	exact := NewNumberContext(MantissaScaleLarge, true)
	if a.IsZero() || b.IsZero() {
		return exact.ToAmount(exact.Int(0), prototype, RoundToNearest)
	}

	q := bigQuotient{
		num:      new(big.Int).Mul(new(big.Int).SetUint64(a.mantissa), new(big.Int).SetUint64(b.mantissa)),
		den:      new(big.Int).SetUint64(c.mantissa),
		exponent: a.exponent + b.exponent - c.exponent,
		roundUp:  mode == RoundUpward,
	}
	if prototype.isIntegral() {
		units := q.units(max(grid, 0), prototype.IsNative())
		return exact.ToAmount(exact.Int(units), prototype, RoundToNearest)
	}

	mantissa, exponent := q.issuedMantissa(grid)
	amount := exact.ToAmount(exact.Number(mantissa, exponent, RoundToNearest), prototype, RoundToNearest)
	if q.roundUp && amount.IsZero() {
		return NewIssuedAmountFromValue(MinMantissa, MinExponent, prototype.Currency, prototype.Issuer)
	}
	return amount
}

// bigQuotient is the exact positive value num / den * 10^exponent.
type bigQuotient struct {
	num, den *big.Int
	exponent int
	roundUp  bool
}

// digits bounds num / den, which lies in (10^(digits-1), 10^(digits+1)).
func (q bigQuotient) digits() int {
	return len(q.num.String()) - len(q.den.String())
}

// at rounds the value to a whole number of 10^grid units.
func (q bigQuotient) at(grid int) *big.Int {
	shift := q.exponent - grid
	// Below a tenth of a unit: skip building a huge power of ten.
	if -shift > q.digits()+2 {
		if q.roundUp {
			return big.NewInt(1)
		}
		return new(big.Int)
	}
	num, den := q.num, q.den
	if shift >= 0 {
		num = new(big.Int).Mul(num, bigPow10(shift))
	} else {
		den = new(big.Int).Mul(den, bigPow10(-shift))
	}
	quotient, remainder := new(big.Int).QuoRem(num, den, new(big.Int))
	if q.roundUp && remainder.Sign() != 0 {
		quotient.Add(quotient, bigOne)
	}
	return quotient
}

// units rounds the value to a multiple of 10^grid whole units of an integral asset.
func (q bigQuotient) units(grid int, native bool) int64 {
	const maxDigits = 19
	if grid > maxDigits || q.digits()+q.exponent-grid > maxDigits+1 {
		panic(mulDivOverflow)
	}
	limit := int64(math.MaxInt64)
	if native {
		limit = maxNativeDrops
	}
	units := q.at(grid)
	units.Mul(units, bigPow10(grid))
	if !units.IsInt64() || units.Int64() > limit {
		panic(mulDivOverflow)
	}
	return units.Int64()
}

// issuedMantissa rounds the value to a multiple of 10^grid that fits a 16-digit mantissa.
func (q bigQuotient) issuedMantissa(grid int) (mantissa int64, exponent int) {
	const mantissaDigits = 16
	// The largest issued amount is below 10^(MaxExponent+16).
	if grid > MaxExponent+mantissaDigits {
		panic(mulDivOverflow)
	}
	grid = max(grid, q.digits()+q.exponent-mantissaDigits, MinExponent)
	mantissa = q.at(grid).Int64()
	// The finest grid can leave a 17th digit: round the exact value again, one decade coarser.
	if mantissa > MaxMantissa+1 {
		grid++
		mantissa = q.at(grid).Int64()
	}
	return mantissa, grid
}

func bigPow10(n int) *big.Int {
	return new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(n)), nil)
}

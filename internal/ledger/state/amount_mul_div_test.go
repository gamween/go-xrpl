package state

import (
	"fmt"
	"math"
	"testing"

	"github.com/stretchr/testify/require"
)

const (
	mulDivDown = RoundDownward
	mulDivUp   = RoundUpward
	finestGrid = MinExponent
)

var mulDivPrototypes = map[string]Amount{
	"IOU": mulDivIOU(0, 0),
	"MPT": mulDivMPT(0),
	"XRP": NewXRPAmountFromInt(0),
}

func mulDivIOU(mantissa int64, exponent int) Amount {
	return NewIssuedAmountFromValue(mantissa, exponent, "USD", "rIssuer")
}

func mulDivMPT(value int64) Amount {
	return NewMPTAmountWithIssuanceID(value, "rIssuer", "00000001AE123A8556F3CF91154711376AFB0F894F832B3D")
}

func largeNumber(mantissa int64, exponent int) XRPLNumber {
	return NewXRPLNumberScaled(mantissa, exponent, MantissaScaleLarge, RoundToNearest)
}

func TestMulDivToAmountRoundsToWholeUnits(t *testing.T) {
	for _, tc := range []struct{ a, b, c, floor, ceil int64 }{
		{7, 1, 2, 3, 4},
		{10, 1, 3, 3, 4},
		{11, 1, 3, 3, 4},
		{6, 1, 3, 2, 2},
		{1, 1, 1000, 0, 1},
		{12, 12, 5, 28, 29},
	} {
		for name, prototype := range mulDivPrototypes {
			t.Run(fmt.Sprintf("%d*%d/%d/%s", tc.a, tc.b, tc.c, name), func(t *testing.T) {
				a, b, c := largeNumber(tc.a, 0), largeNumber(tc.b, 0), largeNumber(tc.c, 0)
				grids := []int{0}
				if prototype.isIntegral() {
					grids = append(grids, finestGrid, -6)
				}
				unit := NewNumberContext(MantissaScaleLarge, true)
				for _, grid := range grids {
					require.Equal(t, unit.ToAmount(unit.Int(tc.floor), prototype, RoundToNearest),
						MulDivToAmount(a, b, c, prototype, mulDivDown, grid))
					require.Equal(t, unit.ToAmount(unit.Int(tc.ceil), prototype, RoundToNearest),
						MulDivToAmount(a, b, c, prototype, mulDivUp, grid))
				}
			})
		}
	}
}

func TestMulDivToAmountRoundsOnce(t *testing.T) {
	one := largeNumber(1, 0)
	smallest := mulDivIOU(MinMantissa, MinExponent)
	zero := mulDivIOU(0, 0)
	big, bigOne, bigPlus := largeNumber(99_999_999_999_999_999, 0), largeNumber(100_000_000_000_000_000, 0), largeNumber(100_000_000_000_000_001, 0)
	assetsTotal, shares := largeNumber(1_367_945_414_764_070_474, 0), largeNumber(8_999_999_999_999_942, 0)
	require.NotEqual(t, assetsTotal, assetsTotal.Mul(shares).Div(shares))

	for _, tc := range []struct {
		name     string
		a, b, c  XRPLNumber
		grid     int
		down, up Amount
	}{
		{"sixteen digits", one, one, largeNumber(3, 0), finestGrid, mulDivIOU(3_333_333_333_333_333, -16), mulDivIOU(3_333_333_333_333_334, -16)},
		{"exact", largeNumber(10, 0), one, largeNumber(4, 0), finestGrid, mulDivIOU(25, -1), mulDivIOU(25, -1)},
		{"carry into a 17th digit", big, one, largeNumber(10, 0), finestGrid, mulDivIOU(9_999_999_999_999_999, 0), mulDivIOU(1, 16)},
		{"below the smallest IOU", largeNumber(3, -90), one, largeNumber(1, 10), finestGrid, zero, smallest},
		{"factor exponents below the smallest IOU", largeNumber(1, -50), largeNumber(1, -50), one, finestGrid, zero, smallest},
		{"far below the smallest IOU", largeNumber(1, -20_000), one, one, finestGrid, zero, smallest},
		{"grid below the smallest IOU", largeNumber(3, -90), one, largeNumber(1, 10), -90, zero, smallest},
		{"grid above the value", largeNumber(3, -90), one, largeNumber(1, 10), -70, zero, mulDivIOU(1, -70)},
		{"exactly the smallest IOU", largeNumber(1, -81), one, one, finestGrid, smallest, smallest},
		{"just below the smallest IOU", largeNumber(9_999_999_999_999_999, -97), one, one, finestGrid, zero, smallest},
		{"last digit at the lowest exponent", largeNumber(1, -80), one, largeNumber(3, 0), finestGrid, mulDivIOU(3_333_333_333_333_333, MinExponent), mulDivIOU(3_333_333_333_333_334, MinExponent)},
		{"grid", largeNumber(2, 0), one, largeNumber(3, 0), -6, mulDivIOU(666_666, -6), mulDivIOU(666_667, -6)},
		{"grid finer than sixteen digits", largeNumber(1_000_000_000, 0), one, largeNumber(3, 0), -30, mulDivIOU(3_333_333_333_333_333, -7), mulDivIOU(3_333_333_333_333_334, -7)},
		{"grid coarser than a unit", largeNumber(1_234, 0), one, one, 2, mulDivIOU(1_200, 0), mulDivIOU(1_300, 0)},
		{"MPT grid coarser than a unit", largeNumber(1_234, 0), one, one, 2, mulDivMPT(1_200), mulDivMPT(1_300)},
		{"product past nineteen digits", assetsTotal, shares, shares, finestGrid, mulDivMPT(1_367_945_414_764_070_474), mulDivMPT(1_367_945_414_764_070_474)},
		{"exact neighbours", big, bigOne, bigPlus, finestGrid, mulDivMPT(99_999_999_999_999_998), mulDivMPT(99_999_999_999_999_999)},
		{"largest MPT", largeNumber(math.MaxInt64, 0), one, one, finestGrid, mulDivMPT(math.MaxInt64), mulDivMPT(math.MaxInt64)},
		{"largest XRP", largeNumber(maxNativeDrops, 0), one, one, finestGrid, NewXRPAmountFromInt(maxNativeDrops), NewXRPAmountFromInt(maxNativeDrops)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.down, MulDivToAmount(tc.a, tc.b, tc.c, tc.down, mulDivDown, tc.grid))
			require.Equal(t, tc.up, MulDivToAmount(tc.a, tc.b, tc.c, tc.up, mulDivUp, tc.grid))
		})
	}
	require.Equal(t, zero, MulDivToAmount(one, one, one, zero, mulDivDown, MaxExponent+16))
	require.Equal(t, mulDivIOU(MinMantissa, MaxExponent), MulDivToAmount(one, one, one, zero, mulDivUp, MaxExponent+15))
}

func TestMulDivToAmountZeroOperand(t *testing.T) {
	for name, prototype := range mulDivPrototypes {
		for _, mode := range []RoundingMode{mulDivDown, mulDivUp} {
			for _, operands := range [][2]int64{{0, 5}, {5, 0}, {0, 0}} {
				t.Run(fmt.Sprintf("%s/%d/%v", name, mode, operands), func(t *testing.T) {
					got := MulDivToAmount(largeNumber(operands[0], 0), largeNumber(operands[1], 0), largeNumber(3, 0), prototype, mode, finestGrid)
					require.Equal(t, prototype, got)
				})
			}
		}
	}
}

func TestMulDivToAmountPanics(t *testing.T) {
	const (
		divideByZero = "XRPLNumber: divide by zero"
		iouOverflow  = "XRPLNumber→IOUAmountValue overflow"
	)
	mpt, iou, xrp := mulDivPrototypes["MPT"], mulDivPrototypes["IOU"], mulDivPrototypes["XRP"]
	one := largeNumber(1, 0)
	for _, tc := range []struct {
		name      string
		a, b, c   XRPLNumber
		prototype Amount
		mode      RoundingMode
		grid      int
		want      string
	}{
		{"past the largest MPT", largeNumber(9, 18), largeNumber(2, 0), one, mpt, mulDivDown, finestGrid, mulDivOverflow},
		{"past the largest XRP", largeNumber(1, 18), one, one, xrp, mulDivDown, finestGrid, mulDivOverflow},
		{"far past the largest MPT", largeNumber(1, 30), largeNumber(1, 30), one, mpt, mulDivDown, finestGrid, mulDivOverflow},
		{"grid past any MPT", one, one, one, mpt, mulDivDown, 20, mulDivOverflow},
		{"grid past any IOU", one, one, one, iou, mulDivDown, MaxExponent + 17, mulDivOverflow},
		{"one unit of the coarsest grid", one, one, one, iou, mulDivUp, MaxExponent + 16, iouOverflow},
		{"past the largest IOU", largeNumber(1, 60), largeNumber(1, 60), one, iou, mulDivDown, finestGrid, iouOverflow},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.PanicsWithValue(t, tc.want, func() {
				MulDivToAmount(tc.a, tc.b, tc.c, tc.prototype, tc.mode, tc.grid)
			})
		})
	}

	zero, negative := largeNumber(0, 0), largeNumber(-1, 0)
	for _, tc := range []struct {
		name    string
		a, b, c XRPLNumber
		want    string
	}{
		{"divided by zero", one, one, zero, divideByZero},
		{"zero divided by zero", zero, one, zero, divideByZero},
		{"negative first factor", negative, one, one, mulDivOverflow},
		{"negative second factor", one, negative, one, mulDivOverflow},
		{"negative divisor", one, one, negative, mulDivOverflow},
		{"zero over a negative divisor", zero, one, negative, mulDivOverflow},
	} {
		for kind, prototype := range mulDivPrototypes {
			t.Run(kind+" "+tc.name, func(t *testing.T) {
				require.PanicsWithValue(t, tc.want, func() {
					MulDivToAmount(tc.a, tc.b, tc.c, prototype, mulDivDown, finestGrid)
				})
			})
		}
	}
}

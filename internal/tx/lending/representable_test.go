package lending

import (
	"math"
	"testing"

	"github.com/LeJamon/go-xrpl/amendment"
	"github.com/LeJamon/go-xrpl/internal/ledger/state"
	"github.com/LeJamon/go-xrpl/internal/tx"
	"github.com/LeJamon/go-xrpl/internal/tx/lending/lmath"
	"github.com/LeJamon/go-xrpl/internal/tx/vault"
	"github.com/LeJamon/go-xrpl/protocol"
)

func recoverPanic(run func()) (recovered any) {
	defer func() { recovered = recover() }()
	run()
	return nil
}

func TestComputeIfRepresentable(t *testing.T) {
	withoutFix := amendment.NewRules([][32]byte{amendment.FeatureLendingProtocol})
	withFix := amendment.NewRules([][32]byte{amendment.FeatureLendingProtocol, amendment.FeatureFixLendingProtocolV1_2})
	number := func(value string) lmath.N { return lendNumForRules(value, withFix) }
	xrp, mpt, iou := lmath.Asset{Native: true, Integral: true}, lmath.Asset{Integral: true}, lmath.Asset{}

	for _, tc := range []struct {
		name    string
		asset   lmath.Asset
		largest string
		above   string
	}{
		{"XRP", xrp, "100000000000000000", "100000000000000001"},
		{"MPT", mpt, "9223372036854775807", "1e19"},
		{"IOU", iou, "9999999999999999e80", "1e96"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			loanValue := func(principal string) func() lmath.N {
				return func() lmath.N {
					return lmath.ComputeLoanProperties(mathRules(withFix), tc.asset, number(principal), 0, minPaymentInterval, 1, 0, 0).LoanState.ValueOutstanding
				}
			}
			if got, ok := lmath.ComputeIfRepresentable(mathRules(withFix), loanValue(tc.largest)); !ok || got.Cmp(number(tc.largest)) != 0 {
				t.Errorf("ComputeIfRepresentable(%s) = %s, %v, want the value", tc.largest, got, ok)
			}
			if _, ok := lmath.ComputeIfRepresentable(mathRules(withFix), loanValue(tc.above)); ok {
				t.Errorf("ComputeIfRepresentable(%s) succeeded", tc.above)
			}
			if recovered := recoverPanic(func() { lmath.ComputeIfRepresentable(mathRules(withoutFix), loanValue(tc.above)) }); recovered == nil {
				t.Errorf("ComputeIfRepresentable(%s) did not panic without the fix", tc.above)
			}
		})
	}

	t.Run("payment factor", func(t *testing.T) {
		loanAt := func(paymentInterval uint32) func() lmath.LoanProperties {
			return func() lmath.LoanProperties {
				return lmath.ComputeLoanProperties(mathRules(withFix), iou, number("1000"), protocol.TenthBipsPerUnity, paymentInterval, 74_000, 0, 0)
			}
		}
		if _, ok := lmath.ComputeIfRepresentable(mathRules(withFix), loanAt(protocol.SecondsInYear)); !ok {
			t.Error("a payment factor in range was refused")
		}
		if _, ok := lmath.ComputeIfRepresentable(mathRules(withFix), loanAt(2*protocol.SecondsInYear)); ok {
			t.Error("a payment factor out of range was accepted")
		}
	})

	t.Run("other panics pass through", func(t *testing.T) {
		var empty []int
		for _, unrelated := range []func() int{
			func() int { panic("unrelated") },
			func() int { return empty[0] },
		} {
			if recovered := recoverPanic(func() { lmath.ComputeIfRepresentable(mathRules(withFix), unrelated) }); recovered == nil {
				t.Error("an unrelated panic was recovered")
			}
		}
	})
}

func TestMinimumBrokerCoverFitsWhenDebtTotalFits(t *testing.T) {
	rules := amendment.NewRules([][32]byte{
		amendment.FeatureLendingProtocol, amendment.FeatureFixCleanup3_2_0, amendment.FeatureFixCleanup3_4_0,
	})
	for _, tc := range []struct {
		name    string
		asset   tx.Asset
		largest int64
	}{
		{"XRP", tx.Asset{Currency: "XRP"}, int64(state.MaxNativeDrops)},
		{"MPT", tx.Asset{MPTIssuanceID: "000000010000000000000000000000000000000000000001"}, math.MaxInt64},
	} {
		t.Run(tc.name, func(t *testing.T) {
			largest := lmath.NumScaled(tc.largest, 0, lendingNumberScale(rules)).String()
			for _, version := range []uint8{0, vault.VaultVersionFixedPrecision} {
				v := &vault.VaultLending{
					VaultInfo:       vault.VaultInfo{Asset: tc.asset},
					LEVersion:       version,
					AssetsTotal:     largest,
					AssetsAvailable: largest,
				}
				for _, below := range []int64{0, 1, 9} {
					debt := lmath.NumScaled(tc.largest-below, 0, lendingNumberScale(rules))
					for _, rate := range []uint32{100_000, 99_999, 50_001, 1} {
						cover := minimumBrokerCoverForVault(debt, rate, v, rules)
						if cover.Cmp(debt) > 0 || !vault.IsRepresentable(tc.asset, cover) {
							t.Errorf("version %d: minimum cover of %s at rate %d = %s", version, debt, rate, cover)
						}
					}
				}
			}
		})
	}
}

package lending

import (
	"testing"

	"github.com/LeJamon/go-xrpl/amendment"
	"github.com/LeJamon/go-xrpl/internal/tx"
	"github.com/LeJamon/go-xrpl/internal/tx/vault"
	"github.com/stretchr/testify/require"
)

func TestFixedDefaultCoverRoundsUpWhenTheBrokerCanPay(t *testing.T) {
	withoutFix := amendment.NewRules([][32]byte{amendment.FeatureLendingProtocol, amendment.FeatureFixCleanup3_4_0})
	withFix := amendment.NewRules([][32]byte{
		amendment.FeatureLendingProtocol, amendment.FeatureFixCleanup3_4_0, amendment.FeatureFixLendingProtocolV1_2,
	})
	usd := tx.Asset{Currency: "USD", Issuer: "rHb9CJAWyB4rj91VRWn96DkukG4bwdtyTh"}
	xrp := tx.Asset{Currency: "XRP"}
	mpt := tx.Asset{MPTIssuanceID: "000000010000000000000000000000000000000000000001"}

	for _, tc := range []struct {
		name                       string
		asset                      tx.Asset
		scale                      uint8
		available, coverAvailable  string
		debt                       string
		minimumRate, liquidateRate uint32
		principal                  string
		want, wantWithoutFix       string
	}{
		{"across a power of ten", usd, 1, "9999999999999999e-1", "5", "1", 100_000, 100_000, "1", "1.1", "0.1"},
		{"below one unit", usd, 1, "1000000000000000", "5", "1", 100_000, 100_000, "0.5", "1", "0"},
		{"across a power of ten, cover too small", usd, 1, "9999999999999999e-1", "1", "1", 100_000, 100_000, "1", "0.1", "0.1"},
		{"below one unit, cover too small", usd, 1, "1000000000000000", "0.1", "1", 9_999, 100_000, "1", "0", "0"},
		{"on the grid", usd, 1, "1000000000000000", "5", "3", 100_000, 100_000, "3", "3", "3"},
		{"far below one unit", usd, 1, "9999999999999999e1", "100", "1e-10", 1, 1, "1e-10", "10", "0"},
		{"capped by the available cover", usd, 6, "1000", "1", "1000000", 100_000, 100_000, "1000000", "1", "1"},
		{"cash finer than the grid", usd, 9, "30423011475e-9", "1e8", "1e9", 10_000, 100_000, "94742309.503", "94742309.50300001", "94742309.50299999"},
		{"exact cover above sixteen digits", usd, 6, "5e-6", "2e11", "123456789012.3457", 33_000, 33_000, "2e11", "13444444323.44446", "13444444323.44444"},
		{"exact cover above sixteen digits, cover too small", usd, 6, "5e-6", "13444444323.44445", "123456789012.3457", 33_000, 33_000, "2e11", "13444444323.44444", "13444444323.44444"},
		{"one drop", xrp, 0, "1000", "1", "100", 1_000, 50_000, "100", "1", "0"},
		{"one MPT unit", mpt, 0, "1000", "1", "100", 1_000, 50_000, "100", "1", "0"},
		{"one MPT unit, cover too small", mpt, 0, "1000", "1", "300", 1_000, 50_000, "100", "1", "1"},
		{"whole units", mpt, 0, "1000", "200", "900", 100_000, 100_000, "150", "150", "150"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := &vault.VaultLending{
				VaultInfo: vault.VaultInfo{Asset: tc.asset}, AssetsAvailable: tc.available,
				LEVersion: vault.VaultVersionFixedPrecision, Scale: tc.scale,
			}
			b := &loanBrokerData{
				CoverAvailable: tc.coverAvailable, DebtTotal: tc.debt,
				CoverRateMinimum: tc.minimumRate, CoverRateLiquidation: tc.liquidateRate,
			}
			for rules, want := range map[*amendment.Rules]string{withFix: tc.want, withoutFix: tc.wantWithoutFix} {
				cover := fixedDefaultCover(b, v, lendNumForRules(tc.principal, rules), rules)
				require.True(t, cover.Equal(lendNumForRules(want, rules)), "cover = %s, want %s", numStr(cover), want)
			}
		})
	}
}

package invariants

import (
	"fmt"
	"testing"

	"github.com/LeJamon/go-xrpl/amendment"
	"github.com/LeJamon/go-xrpl/internal/ledger/state"
	"github.com/LeJamon/go-xrpl/keylet"
	"github.com/LeJamon/go-xrpl/ledger/entry"
	"github.com/LeJamon/go-xrpl/protocol"
	"github.com/stretchr/testify/require"
)

func TestValidVaultReceiverGainIsPaidFor(t *testing.T) {
	holder, holderAddr := vvTestAccount(t, 0x11)
	pseudo, pseudoAddr := vvTestAccount(t, 0x22)
	issuer, issuerAddr := vvTestAccount(t, 0x33)
	shares := keylet.MakeMPTID(1, pseudo)
	vault := func(assets string) []byte {
		return vvCraftIOUVault(t, holderAddr, pseudoAddr, issuerAddr, shares, assets, assets)
	}
	const (
		unitBelow = "1000000000000000000"
		coarse    = "1000000000000001000"
		unitAbove = "1000000000000002000"

		overpaidWithdrawal = "withdrawal must not increase destination balance by more than vault balance decreased"
		overpaidDeposit    = "deposit must not increase vault balance by more than depositor balance decreased"
	)

	for _, tc := range []struct {
		name                      string
		vaultBefore, vaultAfter   string
		holderBefore, holderAfter string
		deposited                 string
		transferRate              uint32
		want                      string
	}{
		{name: "withdraw 10 and receive a unit", vaultBefore: "2000", vaultAfter: "1990", holderBefore: coarse, holderAfter: unitAbove, want: overpaidWithdrawal},
		{name: "withdraw 600 rounded to a unit", vaultBefore: "2000", vaultAfter: "1400", holderBefore: coarse, holderAfter: unitAbove},
		{name: "withdraw 495 rounded twice to a unit", vaultBefore: "2000", vaultAfter: "1505", holderBefore: coarse, holderAfter: unitAbove},
		{name: "withdraw 490 and receive a unit", vaultBefore: "2000", vaultAfter: "1510", holderBefore: coarse, holderAfter: unitAbove, want: overpaidWithdrawal},
		{name: "withdraw 600 without the transfer fee", vaultBefore: "2000", vaultAfter: "1400", holderBefore: coarse, holderAfter: unitAbove, transferRate: 1_250_000_000},
		{name: "withdraw nothing and receive a coarse unit", vaultBefore: "0", vaultAfter: "0", holderBefore: coarse, holderAfter: unitAbove, want: overpaidWithdrawal},
		{name: "withdraw nothing and receive a fine unit", vaultBefore: "0", vaultAfter: "0", holderBefore: "100000000000000.1", holderAfter: "100000000000000.2", want: overpaidWithdrawal},
		{name: "deposit 2000 for a unit", vaultBefore: "2000", vaultAfter: "4000", holderBefore: coarse, holderAfter: unitBelow, deposited: "2000", want: overpaidDeposit},
		{name: "deposit 600 for a unit", vaultBefore: "2000", vaultAfter: "2600", holderBefore: coarse, holderAfter: unitBelow, deposited: "600"},
		{name: "deposit 1505 rounded twice to a unit", vaultBefore: "2000", vaultAfter: "3505", holderBefore: coarse, holderAfter: unitBelow, deposited: "1505"},
		{name: "deposit 1510 for a unit", vaultBefore: "2000", vaultAfter: "3510", holderBefore: coarse, holderAfter: unitBelow, deposited: "1510", want: overpaidDeposit},
	} {
		for _, fix := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/fix %t", tc.name, fix), func(t *testing.T) {
				features := [][32]byte{
					amendment.FeatureSingleAssetVault, amendment.FeatureFixCleanup3_1_3, amendment.FeatureFixCleanup3_2_0,
					amendment.FeatureFixCleanup3_3_0, amendment.FeatureFixCleanup3_4_0, amendment.FeatureFixCleanup3_5_0,
				}
				want := ""
				if fix {
					features = append(features, amendment.FeatureFixLendingProtocolV1_2)
					want = tc.want
				}
				tx, sharesAfter := vvTx{txType: protocol.TxTypeVaultWithdraw, acct: holderAddr, flat: map[string]any{}}, uint64(995)
				if tc.deposited != "" {
					tx.txType, sharesAfter = protocol.TxTypeVaultDeposit, 1005
					tx.flat["Amount"] = map[string]any{"currency": "USD", "issuer": issuerAddr, "value": tc.deposited}
				}
				entries := []InvariantEntry{
					{EntryType: entry.TypeVault, Before: vault(tc.vaultBefore), After: vault(tc.vaultAfter)},
					vvIssuanceEntry(t, pseudo, shares, 1000, sharesAfter),
					vvMPTokenEntry(t, holder, shares, 1000, sharesAfter),
					vvIOULineEntry(t, holder, issuer, tc.holderBefore, tc.holderAfter),
				}
				if tc.vaultBefore != tc.vaultAfter {
					entries = append(entries, vvIOULineEntry(t, pseudo, issuer, tc.vaultBefore, tc.vaultAfter))
				}
				view := mapView{data: map[[32]byte][]byte{
					keylet.Account(issuer).Key: mustSerializeAccount(t, &state.AccountRoot{Account: issuerAddr, TransferRate: tc.transferRate}),
				}}

				got := ""
				if violation := checkValidVault(tx, TesSUCCESS, 0, entries, view, amendment.NewRules(features)); violation != nil {
					got = violation.Message
				}
				require.Equal(t, want, got)
			})
		}
	}
}

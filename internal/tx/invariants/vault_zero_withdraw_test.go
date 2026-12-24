package invariants

import (
	"encoding/hex"
	"strings"
	"testing"

	"github.com/LeJamon/go-xrpl/amendment"
	"github.com/LeJamon/go-xrpl/keylet"
	"github.com/LeJamon/go-xrpl/ledger/entry"
	"github.com/LeJamon/go-xrpl/protocol"
	"github.com/stretchr/testify/require"
)

func dustExitRules() *amendment.Rules {
	return amendment.NewRules([][32]byte{
		amendment.FeatureSingleAssetVault, amendment.FeatureFixCleanup3_1_3, amendment.FeatureFixCleanup3_2_0,
		amendment.FeatureFixCleanup3_4_0, amendment.FeatureFixLendingProtocolV1_2,
	})
}

type shareTokenView struct {
	stubView
	token InvariantEntry
}

func (v shareTokenView) Read(k keylet.Keylet) ([]byte, error) {
	if k.Key == v.token.Key {
		return v.token.After, nil
	}
	return nil, nil
}

func TestValidVaultDustExit(t *testing.T) {
	_, pseudo, ownerAddr, pseudoAddr, shares := vvTestIDs()
	issuer, issuerAddr := vvTestAccount(t, 0x33)
	holder, holderAddr := vvTestAccount(t, 0x44)
	assetID := keylet.MakeMPTID(1, issuer)
	asset := map[string]any{"mpt_issuance_id": strings.ToUpper(hex.EncodeToString(assetID[:]))}
	for _, tc := range []struct {
		name         string
		total        string
		held, burned uint64
		withoutFix   bool
		valid        bool
	}{
		{name: "whole balance worth nothing", total: "2", held: 10, burned: 10, valid: true},
		{name: "whole balance worth ten units", total: "30", held: 10, burned: 10},
		{name: "whole balance worth one unit", total: "3", held: 10, burned: 10},
		{name: "holder keeps shares", total: "2", held: 11, burned: 10},
		{name: "without fixLendingProtocolV1_2", total: "2", held: 10, burned: 10, withoutFix: true},
	} {
		for _, transaction := range []struct {
			message string
			tx      vvTx
		}{
			{"withdrawal must change vault balance", vvTx{txType: protocol.TxTypeVaultWithdraw, acct: holderAddr, flat: map[string]any{}}},
			{"clawback must change vault balance", vvTx{txType: protocol.TxTypeVaultClawback, acct: issuerAddr, flat: map[string]any{"Holder": holderAddr}}},
		} {
			t.Run(tc.name+"/"+transaction.tx.txType.String(), func(t *testing.T) {
				vault := vvCraftVaultAsset(t, ownerAddr, pseudoAddr, asset, shares, tc.total, tc.total, "", "")
				token := vvMPTokenEntry(t, holder, shares, tc.held, tc.held-tc.burned)
				entries := []InvariantEntry{
					{EntryType: entry.TypeVault, Before: vault, After: vault},
					vvIssuanceEntry(t, pseudo, shares, 30, 30-tc.burned),
					token,
				}
				rules := dustExitRules()
				if tc.withoutFix {
					rules = savFixedRules()
				}
				violation := checkValidVault(transaction.tx, TesSUCCESS, 0, entries, shareTokenView{token: token}, rules)
				if tc.valid {
					require.Nil(t, violation)
					return
				}
				require.NotNil(t, violation)
				require.Equal(t, transaction.message, violation.Message)
			})
		}
	}
}

func TestValidVaultZeroWithdrawalScope(t *testing.T) {
	owner, pseudo, ownerAddr, pseudoAddr, shares := vvTestIDs()
	issuer, issuerAddr := vvTestAccount(t, 0x33)
	_, destination := vvTestAccount(t, 0x44)
	vault := func(total string) []byte {
		return vvCraftVaultAsset(t, ownerAddr, pseudoAddr, map[string]any{"currency": "USD", "issuer": issuerAddr}, shares, total, "0", "", "10")
	}
	for _, tc := range []struct {
		name        string
		cleanup     bool
		without320  bool
		lending     bool
		beforeTotal string
		afterTotal  string
		ownerAfter  uint64
		extra       string
		destination string
		want        string
	}{
		{name: "fully impaired", cleanup: true},
		{name: "fully impaired with recoverable loans", cleanup: true, lending: true, want: "withdrawal must change vault balance"},
		{name: "legacy", want: "withdrawal must change vault balance"},
		{name: "positive effective assets", cleanup: true, beforeTotal: "11", afterTotal: "11", want: "withdrawal must change vault balance"},
		{name: "unfunded recipient credit", cleanup: true, extra: "recipient", want: "withdrawal must change vault and destination balance by equal amount"},
		{name: "sender credit with distinct destination", cleanup: true, extra: "recipient", destination: destination, want: "withdrawal must change one destination balance"},
		{name: "unchanged holder shares", cleanup: true, ownerAfter: 2, want: "withdrawal must decrease depositor shares"},
		{name: "changed vault totals", cleanup: true, afterTotal: "11", want: "withdrawal and assets outstanding must add up"},
		{name: "changed vault totals without fixCleanup3_2_0", cleanup: true, without320: true, afterTotal: "11", want: "withdrawal and assets outstanding must add up"},
		{name: "vault credited", cleanup: true, extra: "vault", want: "withdrawal must decrease vault balance"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before, after, ownerAfter := tc.beforeTotal, tc.afterTotal, tc.ownerAfter
			if before == "" {
				before = "10"
			}
			if after == "" {
				after = "10"
			}
			if ownerAfter == 0 {
				ownerAfter = 1
			}
			entries := make([]InvariantEntry, 0, 4)
			entries = append(entries,
				InvariantEntry{EntryType: entry.TypeVault, Before: vault(before), After: vault(after)},
				vvIssuanceEntry(t, pseudo, shares, 10, 9),
				vvMPTokenEntry(t, owner, shares, 2, ownerAfter),
			)
			if tc.extra != "" {
				account := owner
				if tc.extra == "vault" {
					account = pseudo
				}
				entries = append(entries, vvIOULineEntry(t, account, issuer, "0", "1"))
			}
			rules := savFixedRules()
			if tc.cleanup {
				rules = amendment.NewRules([][32]byte{amendment.FeatureSingleAssetVault, amendment.FeatureFixCleanup3_1_3, amendment.FeatureFixCleanup3_2_0, amendment.FeatureFixCleanup3_4_0})
			}
			if tc.without320 {
				rules = amendment.NewRules([][32]byte{amendment.FeatureSingleAssetVault, amendment.FeatureFixCleanup3_1_3, amendment.FeatureFixCleanup3_4_0})
			}
			if tc.lending {
				rules = dustExitRules()
			}
			transaction := vvTx{txType: protocol.TxTypeVaultWithdraw, acct: ownerAddr, flat: map[string]any{}}
			if tc.destination != "" {
				transaction.flat["Destination"] = tc.destination
			}
			violation := checkValidVault(transaction, TesSUCCESS, 0, entries, stubView{}, rules)
			if tc.want == "" {
				require.Nil(t, violation)
			} else {
				require.NotNil(t, violation)
				require.Equal(t, tc.want, violation.Message)
			}
		})
	}
}

package lending

import (
	"math"
	"testing"

	"github.com/LeJamon/go-xrpl/amendment"
	"github.com/LeJamon/go-xrpl/internal/ledger/state"
	"github.com/LeJamon/go-xrpl/internal/tx"
	"github.com/LeJamon/go-xrpl/internal/tx/mptutil"
	"github.com/LeJamon/go-xrpl/internal/tx/ter"
	"github.com/LeJamon/go-xrpl/internal/tx/vault"
	"github.com/LeJamon/go-xrpl/keylet"
)

func TestLoanReferenceBounds(t *testing.T) {
	tests := []struct {
		name    string
		missing bool
		count   uint64
		change  func(*tx.ApplyContext, *vault.VaultLending) ter.Result
		want    ter.Result
		after   uint64
	}{
		{name: "add", change: addLoanReference, want: ter.TesSUCCESS, after: 1},
		{name: "add at the maximum", count: math.MaxUint64, change: addLoanReference, want: ter.TecINTERNAL, after: math.MaxUint64},
		{name: "add without an issuance", missing: true, change: addLoanReference, want: ter.TecOBJECT_NOT_FOUND},
		{name: "remove", count: 1, change: removeLoanReference, want: ter.TesSUCCESS},
		{name: "remove at zero", change: removeLoanReference, want: ter.TecINTERNAL},
		{name: "remove without an issuance", missing: true, change: removeLoanReference, want: ter.TecINTERNAL},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			issuer := repeatedAccountID(0x31)
			id := keylet.MakeMPTID(7, issuer)
			rules := amendment.NewRules([][32]byte{amendment.FeatureFixLendingProtocolV1_2})
			view := &coverClawbackView{data: make(map[[32]byte][]byte), rules: rules}
			if !tc.missing {
				data, err := state.SerializeMPTokenIssuance(&state.MPTokenIssuanceData{Issuer: issuer, Sequence: 7, ReferenceCount: tc.count})
				if err != nil {
					t.Fatalf("serialize issuance: %v", err)
				}
				view.data[keylet.MPTIssuance(id).Key] = data
			}
			ctx := &tx.ApplyContext{View: view, Config: tx.EngineConfig{Rules: rules}}
			lendingVault := &vault.VaultLending{
				LEVersion: vault.VaultVersionFixedPrecision,
				VaultInfo: vault.VaultInfo{Asset: tx.Asset{MPTIssuanceID: mptutil.EncodeID(id)}},
			}

			if got := tc.change(ctx, lendingVault); got != tc.want {
				t.Fatalf("result = %v, want %v", got, tc.want)
			}
			if tc.missing {
				return
			}
			issuance, _, r := mptutil.ReadIssuance(view, id)
			if r != ter.TesSUCCESS {
				t.Fatalf("read issuance: %v", r)
			}
			if issuance.ReferenceCount != tc.after {
				t.Errorf("ReferenceCount = %d, want %d", issuance.ReferenceCount, tc.after)
			}
		})
	}
}

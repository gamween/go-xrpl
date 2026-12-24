package lending

import (
	"math"

	"github.com/LeJamon/go-xrpl/internal/ledger/state"
	"github.com/LeJamon/go-xrpl/internal/tx"
	"github.com/LeJamon/go-xrpl/internal/tx/mptutil"
	"github.com/LeJamon/go-xrpl/internal/tx/ter"
	"github.com/LeJamon/go-xrpl/internal/tx/vault"
	"github.com/LeJamon/go-xrpl/keylet"
)

// addLoanReference counts a new loan of the vault on its MPT issuance.
func addLoanReference(ctx *tx.ApplyContext, v *vault.VaultLending) ter.Result {
	if !vault.CountsLoans(ctx.Rules(), v.LEVersion, v.Asset) {
		return ter.TesSUCCESS
	}
	issuance, key, r := readVaultIssuance(ctx, v)
	if r != ter.TesSUCCESS {
		return r
	}
	if issuance.ReferenceCount == math.MaxUint64 {
		return ter.TecINTERNAL
	}
	issuance.ReferenceCount++
	return updateIssuance(ctx, key, issuance)
}

// removeLoanReference takes a paid off or defaulted loan of the vault off its MPT issuance.
func removeLoanReference(ctx *tx.ApplyContext, v *vault.VaultLending) ter.Result {
	if !vault.CountsLoans(ctx.Rules(), v.LEVersion, v.Asset) {
		return ter.TesSUCCESS
	}
	issuance, key, r := readVaultIssuance(ctx, v)
	if r == ter.TecOBJECT_NOT_FOUND {
		return ter.TecINTERNAL
	}
	if r != ter.TesSUCCESS {
		return r
	}
	if issuance.ReferenceCount == 0 {
		return ter.TecINTERNAL
	}
	issuance.ReferenceCount--
	return updateIssuance(ctx, key, issuance)
}

func readVaultIssuance(ctx *tx.ApplyContext, v *vault.VaultLending) (*state.MPTokenIssuanceData, keylet.Keylet, ter.Result) {
	id, err := mptutil.DecodeID(v.Asset.MPTIssuanceID)
	if err != nil {
		return nil, keylet.Keylet{}, ter.TefINTERNAL
	}
	return mptutil.ReadIssuance(ctx.View, id)
}

func updateIssuance(ctx *tx.ApplyContext, key keylet.Keylet, issuance *state.MPTokenIssuanceData) ter.Result {
	data, err := state.SerializeMPTokenIssuance(issuance)
	if err != nil {
		return ter.TefINTERNAL
	}
	if err := ctx.View.Update(key, data); err != nil {
		return ter.TefINTERNAL
	}
	return ter.TesSUCCESS
}

package vault

import (
	"github.com/LeJamon/go-xrpl/amendment"
	"github.com/LeJamon/go-xrpl/internal/ledger/state"
	"github.com/LeJamon/go-xrpl/internal/tx"
)

// shareExchange converts between a vault's asset and its shares.
type shareExchange struct {
	assetsTotal    state.XRPLNumber
	lossUnrealized state.XRPLNumber
	shareTotal     state.XRPLNumber
	asset          tx.Asset
	scale          uint8
	// exact selects the fixLendingProtocolV1_2 conversions, whose asset results land on grid.
	exact bool
	grid  int
}

func newShareExchange(vd *vaultData, outstanding uint64, rules *amendment.Rules) shareExchange {
	e := shareExchange{
		assetsTotal:    mustVaultNumber(vd.AssetsTotal, rules),
		lossUnrealized: mustVaultNumber(vd.LossUnrealized, rules),
		shareTotal:     state.NewXRPLNumberScaled(int64(outstanding), 0, vaultNumberScale(rules), state.RoundToNearest),
		asset:          vaultAssetOf(vd),
		scale:          vd.Scale,
		exact:          rules.Enabled(amendment.FeatureFixLendingProtocolV1_2),
		grid:           state.MinExponent,
	}
	if vd.LEVersion == VaultVersionFixedPrecision {
		e.assetsTotal = fixedTotal(mustVaultNumber(vd.AssetsAvailable, rules), mustVaultNumber(vd.AssetsDeployed, rules))
		e.grid = baseScaleForAsset(e.asset, vd.Scale)
	}
	return e
}

// waiveLoss prices the shares as if the unrealized loss were recovered.
func (e shareExchange) waiveLoss() shareExchange {
	e.lossUnrealized = state.NewXRPLNumberScaled(0, 0, e.assetsTotal.MantissaScale(), state.RoundToNearest)
	return e
}

// assetsToSharesDeposit returns the shares minted for a deposit, rounded down.
func (e shareExchange) assetsToSharesDeposit(assets state.XRPLNumber) state.XRPLNumber {
	switch {
	case e.assetsTotal.IsZero():
		return assets.Mul(pow10(e.scale)).Truncate()
	case e.exact:
		return e.mulDivShares(assets, e.assetsTotal)
	}
	return e.shareTotal.Mul(assets).Div(e.assetsTotal).Truncate()
}

// sharesToAssetsDeposit returns the assets charged for freshly minted shares.
func (e shareExchange) sharesToAssetsDeposit(shares state.XRPLNumber) state.XRPLNumber {
	integral := vaultAssetIntegral(e.asset)
	switch {
	case e.assetsTotal.IsZero():
		return shares.Div(pow10(e.scale)).RoundToAsset(integral)
	case e.exact:
		return e.mulDivAssets(e.assetsTotal, shares, state.RoundUpward)
	}
	return e.assetsTotal.Mul(shares).Div(e.shareTotal).RoundToAsset(integral)
}

// assetsTotalForWithdrawal is the asset total that backs redeemed shares.
func (e shareExchange) assetsTotalForWithdrawal() state.XRPLNumber {
	return e.assetsTotal.Sub(e.lossUnrealized)
}

// assetsToSharesWithdraw returns the shares redeemed for a withdrawal; an exact conversion always truncates.
func (e shareExchange) assetsToSharesWithdraw(assets state.XRPLNumber, truncate bool) state.XRPLNumber {
	total := e.assetsTotalForWithdrawal()
	if total.IsZero() {
		return total
	}
	if e.exact {
		return e.mulDivShares(assets, total)
	}
	shares := e.shareTotal.Mul(assets).Div(total)
	if truncate {
		return shares.Truncate()
	}
	return shares.RoundToAsset(true)
}

// sharesToAssetsWithdraw returns the assets that shares redeem.
func (e shareExchange) sharesToAssetsWithdraw(shares state.XRPLNumber) state.XRPLNumber {
	total := e.assetsTotalForWithdrawal()
	if total.IsZero() {
		return total
	}
	if e.exact {
		return e.mulDivAssets(total, shares, state.RoundDownward)
	}
	return total.Mul(shares).Div(e.shareTotal).RoundToAsset(vaultAssetIntegral(e.asset))
}

func (e shareExchange) mulDivShares(assets, assetsTotal state.XRPLNumber) state.XRPLNumber {
	shares := state.NewMPTAmountDirect(0, "", "")
	return e.number(state.MulDivToAmount(e.shareTotal, assets, assetsTotal, shares, state.RoundDownward, 0))
}

func (e shareExchange) mulDivAssets(assetsTotal, shares state.XRPLNumber, mode state.RoundingMode) state.XRPLNumber {
	return e.number(state.MulDivToAmount(assetsTotal, shares, e.shareTotal, zeroAmount(e.asset), mode, e.grid))
}

func (e shareExchange) number(amount state.Amount) state.XRPLNumber {
	return state.NewNumberContext(e.assetsTotal.MantissaScale(), true).FromAmount(amount, state.RoundToNearest)
}

// isDustExit lets a holder burn its whole balance for nothing, or two such holders could never empty the vault.
func isDustExit(view tx.ReadOnlyLedgerView, vd *vaultData, exchange shareExchange, holderID [20]byte, shares uint64) bool {
	exchange = exchange.waiveLoss()
	burned := state.NewXRPLNumberScaled(int64(shares), 0, exchange.shareTotal.MantissaScale(), state.RoundToNearest)
	if !exchange.exact || exchange.assetsTotal.IsZero() || burned.Equal(exchange.shareTotal) {
		return false
	}
	return holderMPTBalance(view, vd.ShareMPTID, holderID) == shares && exchange.sharesToAssetsWithdraw(burned).IsZero()
}

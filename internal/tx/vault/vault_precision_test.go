package vault

import (
	"bytes"
	"encoding/hex"
	"testing"

	"github.com/LeJamon/go-xrpl/amendment"
	"github.com/LeJamon/go-xrpl/internal/ledger/state"
	"github.com/LeJamon/go-xrpl/internal/tx"
	"github.com/LeJamon/go-xrpl/internal/tx/ter"
	"github.com/LeJamon/go-xrpl/keylet"
)

func precisionRules(fix340 bool) *amendment.Rules {
	b := amendment.NewRulesBuilder().FromPreset(amendment.PresetAllSupported)
	if fix340 {
		b.Enable(amendment.FeatureFixCleanup3_4_0)
	} else {
		b.Disable(amendment.FeatureFixCleanup3_4_0)
	}
	return b.Build()
}

func precisionVaultID() (id [32]byte) {
	for i := range id {
		id[i] = 0x55
	}
	return id
}

func precisionVaultIDHex() string {
	id := precisionVaultID()
	return hex.EncodeToString(id[:])
}

func TestDefaultVaultVersion(t *testing.T) {
	v11 := amendment.FeatureLendingProtocolV1_1
	cleanup := amendment.FeatureFixCleanup3_4_0
	fix := amendment.FeatureFixLendingProtocolV1_2
	v13 := amendment.FeatureLendingProtocolV1_3
	cases := []struct {
		name    string
		enabled [][32]byte
		want    uint8
	}{
		{"none", nil, 0},
		{"without LendingProtocolV1_1", [][32]byte{cleanup, fix, v13}, 0},
		{"LendingProtocolV1_1 alone", [][32]byte{v11}, VaultVersionCashBasis},
		{"without fixLendingProtocolV1_2 and LendingProtocolV1_3", [][32]byte{v11, cleanup}, VaultVersionCashBasis},
		{"without fixCleanup3_4_0", [][32]byte{v11, fix, v13}, VaultVersionCashBasis},
		{"fixLendingProtocolV1_2", [][32]byte{v11, cleanup, fix}, VaultVersionFixedPrecision},
		{"LendingProtocolV1_3", [][32]byte{v11, cleanup, v13}, VaultVersionFixedPrecision},
		{"both", [][32]byte{v11, cleanup, fix, v13}, VaultVersionFixedPrecision},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := DefaultVaultVersion(amendment.NewRules(c.enabled)); got != c.want {
				t.Fatalf("DefaultVaultVersion() = %d, want %d", got, c.want)
			}
		})
	}
	if got := DefaultVaultVersion(nil); got != 0 {
		t.Fatalf("DefaultVaultVersion(nil) = %d, want 0", got)
	}
}

func TestFixedPrecisionVaultUsesDeployedRailAndPosteriorGrid(t *testing.T) {
	rules := precisionRules(true)
	v := &VaultLending{
		VaultInfo:       VaultInfo{Asset: tx.Asset{Currency: "USD", Issuer: "r3KMm9e9mW6Y4J6Yv8qQ8F5wF7s6fP4eTQ"}},
		LEVersion:       VaultVersionFixedPrecision,
		AssetsTotal:     "100.123456",
		AssetsAvailable: "100.123456",
		AssetsDeployed:  "12.345678",
		Scale:           6,
	}

	total := v.AssetsTotalNumber(rules)
	if want := mustVaultNumber("112.469134", rules); total.Cmp(want) != 0 {
		t.Fatalf("AssetsTotalNumber() = %s, want %s", total, want)
	}
	if got := VaultBaseScaleForLending(v, rules); got != -6 {
		t.Fatalf("VaultBaseScaleForLending() = %d, want -6", got)
	}

	raw := mustVaultNumber("0.1234569", rules)
	if got, want := CreditToPosteriorVaultScale(v, raw, state.RoundDownward, rules), mustVaultNumber("0.123456", rules); got.Cmp(want) != 0 {
		t.Fatalf("CreditToPosteriorVaultScale() = %s, want %s", got, want)
	}
	if got, want := DebitToPosteriorVaultScale(v, raw, rules), mustVaultNumber("0.123456", rules); got.Cmp(want) != 0 {
		t.Fatalf("DebitToPosteriorVaultScale() = %s, want %s", got, want)
	}
	if got := RoundToPosteriorVaultScale(v, mustVaultNumber("0.0000009", rules), rules); !got.IsZero() {
		t.Fatalf("sub-grid posterior deposit = %s, want zero", got)
	}

	if !IsOnAssetBaseGrid(v.Asset, mustVaultNumber("1.000001", rules), -6) {
		t.Fatal("1.000001 should be on the fixed base grid")
	}
	if IsOnAssetBaseGrid(v.Asset, mustVaultNumber("1.0000011", rules), -6) {
		t.Fatal("1.0000011 should not be on the fixed base grid")
	}
}

func TestVaultDepositApplyMPTUpdatesAssetAndShareRails(t *testing.T) {
	view, deposit, assetID, depositorID := vaultDepositFixture(t, 0, true)
	rules := precisionRules(true)
	view.rules = rules

	var pseudoID [20]byte
	for i := range pseudoID {
		pseudoID[i] = 0x44
	}
	shareID := keylet.MakeMPTID(1, pseudoID)
	assetIssuer := deposit.Amount.Issuer
	assetHex := hex.EncodeToString(assetID[:])

	issuance := &state.MPTokenIssuanceData{
		Issuer:            pseudoID,
		Sequence:          1,
		OutstandingAmount: 1000,
	}
	view.data[keylet.MPTIssuance(shareID).Key] = mustIssuance(t, issuance)
	view.data[keylet.MPTokenByID(shareID, depositorID).Key] = mustToken(t, &state.MPTokenData{
		Account:           depositorID,
		MPTokenIssuanceID: shareID,
	})
	view.data[keylet.MPTokenByID(assetID, depositorID).Key] = mustToken(t, &state.MPTokenData{
		Account:           depositorID,
		MPTokenIssuanceID: assetID,
		MPTAmount:         100,
	})
	view.data[keylet.MPTokenByID(assetID, pseudoID).Key] = mustToken(t, &state.MPTokenData{
		Account:           pseudoID,
		MPTokenIssuanceID: assetID,
		MPTAmount:         1000,
	})

	depositor := state.EncodeAccountIDSafe(depositorID)
	ctx := buildArmsCtx(t, newMPTArmsView(), depositorID, rules)
	ctx.View = view
	deposit.Account = depositor
	deposit.Amount = state.NewMPTAmountWithIssuanceID(100, assetIssuer, assetHex)

	if got := deposit.Apply(ctx); got != ter.TesSUCCESS {
		t.Fatalf("Apply() = %v, want tesSUCCESS", got)
	}

	updated, err := parseVault(view.data[keylet.VaultByID(precisionVaultID()).Key])
	if err != nil {
		t.Fatalf("parse updated vault: %v", err)
	}
	total, err := vaultNumber(updated.AssetsTotal)
	if err != nil {
		t.Fatalf("parse AssetsTotal: %v", err)
	}
	available, err := vaultNumber(updated.AssetsAvailable)
	if err != nil {
		t.Fatalf("parse AssetsAvailable: %v", err)
	}
	wantTotal := state.NewXRPLNumber(1100, 0)
	if !total.Equal(wantTotal) || !available.Equal(wantTotal) {
		t.Fatalf("vault totals = (%s, %s), want (1100, 1100)", updated.AssetsTotal, updated.AssetsAvailable)
	}
	updatedIssuance, err := state.ParseMPTokenIssuance(view.data[keylet.MPTIssuance(shareID).Key])
	if err != nil {
		t.Fatalf("parse share issuance: %v", err)
	}
	if got, want := updatedIssuance.OutstandingAmount, uint64(1100); got != want {
		t.Fatalf("share outstanding = %d, want %d", got, want)
	}
	shares, err := state.ParseMPToken(view.data[keylet.MPTokenByID(shareID, depositorID).Key])
	if err != nil {
		t.Fatalf("parse holder shares: %v", err)
	}
	if got, want := shares.MPTAmount, uint64(100); got != want {
		t.Fatalf("holder shares = %d, want %d", got, want)
	}
	depositorAsset, err := state.ParseMPToken(view.data[keylet.MPTokenByID(assetID, depositorID).Key])
	if err != nil {
		t.Fatalf("parse depositor asset: %v", err)
	}
	vaultAsset, err := state.ParseMPToken(view.data[keylet.MPTokenByID(assetID, pseudoID).Key])
	if err != nil {
		t.Fatalf("parse vault asset: %v", err)
	}
	if depositorAsset.MPTAmount != 0 || vaultAsset.MPTAmount != 1100 {
		t.Fatalf("asset balances = (%d, %d), want (0, 1100)", depositorAsset.MPTAmount, vaultAsset.MPTAmount)
	}
}

type vaultDepositIOUFixture struct {
	view        *vaultDepositView
	deposit     *VaultDeposit
	ctx         *tx.ApplyContext
	rules       *amendment.Rules
	issuerAddr  string
	depositorID [20]byte
	issuerID    [20]byte
	pseudoID    [20]byte
	shareID     [24]byte
	vaultID     [32]byte
	shareTotal  uint64
}

func newVaultDepositIOUFixture(t *testing.T) vaultDepositIOUFixture {
	t.Helper()
	view := newVaultDepositView()
	rules := precisionRules(true)
	view.rules = rules
	var issuerID, depositorID, ownerID, pseudoID [20]byte
	for i := range issuerID {
		issuerID[i] = 0x11
		depositorID[i] = 0x22
		ownerID[i] = 0x33
		pseudoID[i] = 0x44
	}
	issuerAddr := vaultDepositAccount(t, view, issuerID, state.LsfDefaultRipple)
	depositorAddr := vaultDepositAccount(t, view, depositorID, 0)
	pseudoAddr := vaultDepositAccount(t, view, pseudoID, 0)
	line := func(accountAddr string, balance int64, exponent int) []byte {
		data, err := state.SerializeRippleState(&state.RippleState{
			Balance:   state.NewIssuedAmountFromValue(balance, exponent, "USD", issuerAddr),
			LowLimit:  state.NewIssuedAmountFromValue(1_000_000, 0, "USD", issuerAddr),
			HighLimit: state.NewIssuedAmountFromValue(1_000_000, 0, "USD", accountAddr),
		})
		if err != nil {
			t.Fatalf("serialize trust line: %v", err)
		}
		return data
	}
	view.data[keylet.Line(depositorID, issuerID, "USD").Key] = line(depositorAddr, -2, -9)
	view.data[keylet.Line(pseudoID, issuerID, "USD").Key] = line(pseudoAddr, 0, 0)

	shareID := keylet.MakeMPTID(1, pseudoID)
	shareTotal := uint64(2_000_000_000_000_001)
	view.data[keylet.MPTIssuance(shareID).Key] = mustIssuance(t, &state.MPTokenIssuanceData{
		Issuer:            pseudoID,
		Sequence:          1,
		OutstandingAmount: shareTotal,
	})
	view.data[keylet.MPTokenByID(shareID, depositorID).Key] = mustToken(t, &state.MPTokenData{
		Account:           depositorID,
		MPTokenIssuanceID: shareID,
	})
	vaultID := precisionVaultID()
	view.data[keylet.VaultByID(vaultID).Key] = mustVault(t, &vaultData{
		Owner:            ownerID,
		Account:          pseudoID,
		Asset:            tx.Asset{Currency: "USD", Issuer: issuerAddr},
		ShareMPTID:       shareID,
		AssetsTotal:      "1000000",
		AssetsAvailable:  "1000000",
		WithdrawalPolicy: VaultStrategyFirstComeFirstServe,
	})
	deposit := NewVaultDeposit(
		depositorAddr,
		hex.EncodeToString(vaultID[:]),
		state.NewIssuedAmountFromValue(2, -9, "USD", issuerAddr),
	)
	ctx := buildArmsCtx(t, newMPTArmsView(), depositorID, rules)
	ctx.View = view
	return vaultDepositIOUFixture{
		view:        view,
		deposit:     deposit,
		ctx:         ctx,
		rules:       rules,
		issuerAddr:  issuerAddr,
		depositorID: depositorID,
		issuerID:    issuerID,
		pseudoID:    pseudoID,
		shareID:     shareID,
		vaultID:     vaultID,
		shareTotal:  shareTotal,
	}
}

func TestVaultDepositChecksMaximumAfterRoundingAvailable(t *testing.T) {
	f := newVaultDepositIOUFixture(t)
	key := keylet.VaultByID(f.vaultID)
	vd, err := parseVault(f.view.data[key.Key])
	if err != nil {
		t.Fatal(err)
	}
	vd.LEVersion = VaultVersionFixedPrecision
	vd.Scale = 10
	vd.AssetsAvailable = "2000000000000001e-25"
	vd.AssetsTotal = vd.AssetsAvailable
	vd.AssetsMaximum = "22e-10"
	f.view.data[key.Key] = mustVault(t, vd)

	// Adding 2e-9 puts the exact sum 1e-25 above the cap. The IOU balance rounds to the cap.
	if got := f.deposit.Apply(f.ctx); got != ter.TesSUCCESS {
		t.Fatalf("Apply() = %v, want tesSUCCESS", got)
	}
	updated, err := ReadVaultLending(f.view, key)
	if err != nil || updated == nil {
		t.Fatalf("read updated vault: %v", err)
	}
	if got := updated.AssetsTotalNumber(f.rules); !got.Equal(mustVaultNumber(vd.AssetsMaximum, f.rules)) {
		t.Fatalf("total = %s, want %s", got, vd.AssetsMaximum)
	}
}

func TestVaultDepositApplyIOUClampPreservesMintedShares(t *testing.T) {
	f := newVaultDepositIOUFixture(t)
	view, rules, issuerAddr := f.view, f.rules, f.issuerAddr
	depositorID, pseudoID, shareID, vaultID, shareTotal := f.depositorID, f.pseudoID, f.shareID, f.vaultID, f.shareTotal

	if got := f.deposit.Apply(f.ctx); got != ter.TesSUCCESS {
		t.Fatalf("Apply() = %v, want tesSUCCESS", got)
	}
	updated, err := parseVault(view.data[keylet.VaultByID(vaultID).Key])
	if err != nil {
		t.Fatalf("parse updated vault: %v", err)
	}
	total, err := vaultNumber(updated.AssetsTotal)
	if err != nil {
		t.Fatalf("parse AssetsTotal: %v", err)
	}
	beforeTotal := state.NewXRPLNumber(1_000_000, 0)
	delta := total.Sub(beforeTotal)
	wantDelta := state.NewXRPLNumber(1, -9)
	if !delta.Equal(wantDelta) {
		t.Fatalf("AssetsTotal delta = %s, want %s", delta, wantDelta)
	}
	available, err := vaultNumber(updated.AssetsAvailable)
	if err != nil {
		t.Fatalf("parse AssetsAvailable: %v", err)
	}
	if !available.Sub(beforeTotal).Equal(wantDelta) {
		t.Fatalf("AssetsAvailable delta = %s, want %s", available.Sub(beforeTotal), wantDelta)
	}
	issuance, err := state.ParseMPTokenIssuance(view.data[keylet.MPTIssuance(shareID).Key])
	if err != nil {
		t.Fatalf("parse share issuance: %v", err)
	}
	if issuance.OutstandingAmount != shareTotal+4 {
		t.Fatalf("share outstanding = %d, want %d", issuance.OutstandingAmount, shareTotal+4)
	}
	shareValue := beforeTotal.Mul(state.NewXRPLNumber(int64(4), 0)).Div(state.NewXRPLNumber(int64(shareTotal), 0))
	if delta.Cmp(shareValue) > 0 {
		t.Fatalf("assets taken = %s exceeds minted share value %s", delta, shareValue)
	}
	discount := shareValue.Sub(delta)
	if discount.Cmp(state.NewXRPLNumber(1, -9)) >= 0 {
		t.Fatalf("share-value discount = %s, want less than one new-total ULP", discount)
	}
	shares, err := state.ParseMPToken(view.data[keylet.MPTokenByID(shareID, depositorID).Key])
	if err != nil {
		t.Fatalf("parse holder shares: %v", err)
	}
	if shares.MPTAmount != 4 {
		t.Fatalf("holder shares = %d, want 4", shares.MPTAmount)
	}
	depositorHolding, err := actualAssetHolding(view, depositorID, tx.Asset{Currency: "USD", Issuer: issuerAddr}, rules)
	if err != nil {
		t.Fatalf("read depositor holding: %v", err)
	}
	pseudoHolding, err := actualAssetHolding(view, pseudoID, tx.Asset{Currency: "USD", Issuer: issuerAddr}, rules)
	if err != nil {
		t.Fatalf("read vault holding: %v", err)
	}
	if depositorHolding.String() != "0.000000001" || pseudoHolding.String() != "0.000000001" {
		t.Fatalf("IOU holdings = (%s, %s), want (1e-9, 1e-9)", depositorHolding, pseudoHolding)
	}
}

func TestVaultWithdrawPrecisionLossPreservesStateForXRPAndIOU(t *testing.T) {
	cases := []struct {
		name   string
		asset  tx.Asset
		amount tx.Amount
	}{
		{name: "XRP", asset: tx.Asset{Currency: "XRP"}, amount: tx.NewXRPAmount(1)},
		{name: "IOU", asset: tx.Asset{Currency: "USD", Issuer: state.EncodeAccountIDSafe([20]byte{0x21})}, amount: state.NewIssuedAmountFromValue(1, 0, "USD", state.EncodeAccountIDSafe([20]byte{0x21}))},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			view := newMPTArmsView()
			var holderID [20]byte
			holderID[19] = 1
			rules := precisionRules(true)
			ctx := buildArmsCtx(t, view, holderID, rules)
			var vaultID [32]byte
			vaultID[31] = byte(len(test.name))
			shareID := keylet.MakeMPTID(1, holderID)
			view.data[keylet.VaultByID(vaultID).Key] = mustVault(t, &vaultData{
				Owner:            holderID,
				Account:          [20]byte{0x33},
				ShareMPTID:       shareID,
				Asset:            test.asset,
				AssetsTotal:      "3",
				AssetsAvailable:  "3",
				WithdrawalPolicy: VaultStrategyFirstComeFirstServe,
			})
			view.data[keylet.MPTIssuance(shareID).Key] = mustIssuance(t, &state.MPTokenIssuanceData{
				Issuer:            holderID,
				Sequence:          1,
				OutstandingAmount: 2,
			})
			before := append([]byte(nil), view.data[keylet.VaultByID(vaultID).Key]...)
			withdraw := NewVaultWithdraw(ctx.Account.Account, hex.EncodeToString(vaultID[:]), test.amount)
			if got := withdraw.Apply(ctx); got != ter.TecPRECISION_LOSS {
				t.Fatalf("Apply() = %v, want tecPRECISION_LOSS", got)
			}
			if got := view.data[keylet.VaultByID(vaultID).Key]; string(got) != string(before) {
				t.Fatal("precision-loss withdrawal changed vault state")
			}
		})
	}
}

func TestVaultWithdrawMPTRequestedAmountHonorsCleanup340(t *testing.T) {
	for _, fix340 := range []bool{false, true} {
		name := "amendment off"
		if fix340 {
			name = "amendment on"
		}
		t.Run(name, func(t *testing.T) {
			f := newVaultClawbackFixture(t, 2)
			rules := precisionRules(fix340)
			f.ctx.Config.Rules = rules
			f.ctx.AccountID = f.holderID
			f.ctx.Account = &state.AccountRoot{
				Account:    clawbackTestAddress(t, f.holderID),
				Balance:    1_000_000_000,
				Sequence:   1,
				OwnerCount: 1,
			}
			f.view.data[keylet.Account(f.holderID).Key] = mustAccountRoot(t, f.holderID, 0)
			f.view.data[keylet.MPTokenByID(f.assetMPTID, f.holderID).Key] = mustToken(t, &state.MPTokenData{
				Account:           f.holderID,
				MPTokenIssuanceID: f.assetMPTID,
			})
			vd := &vaultData{
				Owner:            f.ownerID,
				Account:          f.pseudoID,
				ShareMPTID:       f.shareMPTID,
				AssetIsMPT:       true,
				AssetMPTID:       f.assetMPTID,
				WithdrawalPolicy: VaultStrategyFirstComeFirstServe,
				AssetsTotal:      "3",
				AssetsAvailable:  "3",
			}
			f.view.data[f.vaultKey.Key] = mustVault(t, vd)
			shareIssuance := clawbackTestIssuance(t, f.view, f.shareMPTID)
			shareIssuance.OutstandingAmount = 2
			f.view.data[keylet.MPTIssuance(f.shareMPTID).Key] = mustIssuance(t, shareIssuance)
			asset := state.NewMPTAmountWithIssuanceID(1, clawbackTestAddress(t, f.assetIssuerID), hex.EncodeToString(f.assetMPTID[:]))
			withdraw := NewVaultWithdraw(f.ctx.Account.Account, precisionVaultIDHex(), asset)
			if got := withdraw.Apply(f.ctx); fix340 && got != ter.TecPRECISION_LOSS {
				t.Fatalf("Apply() = %v, want tecPRECISION_LOSS", got)
			} else if !fix340 && got != ter.TesSUCCESS {
				t.Fatalf("Apply() = %v, want tesSUCCESS", got)
			}
			updated := clawbackTestIssuance(t, f.view, f.shareMPTID)
			shares := clawbackTestToken(t, f.view, f.shareMPTID, f.holderID)
			assetToken := clawbackTestToken(t, f.view, f.assetMPTID, f.pseudoID)
			if fix340 {
				if updated.OutstandingAmount != 2 || shares.MPTAmount != 2 || assetToken.MPTAmount != 100 {
					t.Fatalf("precision-loss state = (%d, %d, %d), want (2, 2, 100)", updated.OutstandingAmount, shares.MPTAmount, assetToken.MPTAmount)
				}
				return
			}
			if updated.OutstandingAmount != 1 || shares.MPTAmount != 1 || assetToken.MPTAmount != 98 {
				t.Fatalf("legacy state = (%d, %d, %d), want (1, 1, 98)", updated.OutstandingAmount, shares.MPTAmount, assetToken.MPTAmount)
			}
		})
	}
}

func TestVaultClawbackMPTRequestedAmountHonorsCleanup340(t *testing.T) {
	for _, fix340 := range []bool{false, true} {
		name := "amendment off"
		if fix340 {
			name = "amendment on"
		}
		t.Run(name, func(t *testing.T) {
			f := newVaultClawbackFixture(t, 2)
			f.ctx.Config.Rules = precisionRules(fix340)
			vd := &vaultData{
				Owner:            f.ownerID,
				Account:          f.pseudoID,
				ShareMPTID:       f.shareMPTID,
				AssetIsMPT:       true,
				AssetMPTID:       f.assetMPTID,
				WithdrawalPolicy: VaultStrategyFirstComeFirstServe,
				AssetsTotal:      "3",
				AssetsAvailable:  "3",
			}
			f.view.data[f.vaultKey.Key] = mustVault(t, vd)
			shareIssuance := clawbackTestIssuance(t, f.view, f.shareMPTID)
			shareIssuance.OutstandingAmount = 2
			f.view.data[keylet.MPTIssuance(f.shareMPTID).Key] = mustIssuance(t, shareIssuance)
			amount := state.NewMPTAmountWithIssuanceID(
				1,
				clawbackTestAddress(t, f.assetIssuerID),
				hex.EncodeToString(f.assetMPTID[:]),
			)
			f.txn.Amount = &amount
			beforeVault := append([]byte(nil), f.view.data[f.vaultKey.Key]...)
			beforeAssetIssuance := clawbackTestIssuance(t, f.view, f.assetMPTID)
			if got := f.txn.Apply(f.ctx); fix340 && got != ter.TecPRECISION_LOSS {
				t.Fatalf("Apply() = %v, want tecPRECISION_LOSS", got)
			} else if !fix340 && got != ter.TesSUCCESS {
				t.Fatalf("Apply() = %v, want tesSUCCESS", got)
			}
			if fix340 {
				if got := f.view.data[f.vaultKey.Key]; string(got) != string(beforeVault) {
					t.Fatal("precision-loss clawback changed vault state")
				}
				assetIssuance := clawbackTestIssuance(t, f.view, f.assetMPTID)
				if assetIssuance.OutstandingAmount != beforeAssetIssuance.OutstandingAmount {
					t.Fatal("precision-loss clawback changed asset issuance")
				}
				return
			}
			updated := clawbackTestIssuance(t, f.view, f.shareMPTID)
			shares := clawbackTestToken(t, f.view, f.shareMPTID, f.holderID)
			assetToken := clawbackTestToken(t, f.view, f.assetMPTID, f.pseudoID)
			assetIssuance := clawbackTestIssuance(t, f.view, f.assetMPTID)
			if updated.OutstandingAmount != 1 || shares.MPTAmount != 1 || assetToken.MPTAmount != 98 || assetIssuance.OutstandingAmount != 98 {
				t.Fatalf("legacy state = (%d, %d, %d, %d), want (1, 1, 98, 98)", updated.OutstandingAmount, shares.MPTAmount, assetToken.MPTAmount, assetIssuance.OutstandingAmount)
			}
		})
	}
}

func TestCreditToPosteriorVaultScaleTruncatesIntegralAsset(t *testing.T) {
	rules := precisionRules(true)
	raw, want := mustVaultNumber("10.6", rules), mustVaultNumber("10", rules)
	for _, asset := range []tx.Asset{
		{Currency: "XRP"},
		{MPTIssuanceID: "000000010000000000000000000000000000000000000001"},
	} {
		v := &VaultLending{
			VaultInfo:       VaultInfo{Asset: asset},
			LEVersion:       VaultVersionFixedPrecision,
			AssetsTotal:     "1000",
			AssetsAvailable: "1000",
		}
		if got := CreditToPosteriorVaultScale(v, raw, state.RoundDownward, rules); got.Cmp(want) != 0 {
			t.Errorf("vault credit for %+v = %s, want %s", asset, got, want)
		}
	}
}

func TestCreditToPosteriorVaultScaleFloorsTheExactSum(t *testing.T) {
	rules := precisionRules(true)
	asset := tx.Asset{Currency: "USD", Issuer: "r3KMm9e9mW6Y4J6Yv8qQ8F5wF7s6fP4eTQ"}
	cases := []struct {
		name      string
		available string
		raw       string
		want      string
		scale     uint8
	}{
		{
			name:      "just under power of ten",
			available: "9999999999999999e-10",
			raw:       "9970000001e-20",
			want:      "0",
			scale:     10,
		},
		{
			name:      "difference is rounded to sixteen digits",
			available: "9e-6",
			raw:       "12345678901234561e-6",
			want:      "1234567890123456e-5",
			scale:     6,
		},
		{
			name:      "downward rounding preserves the precise balance",
			available: "4218667505995833e-10",
			raw:       "4004426170440612e-8",
			want:      "4004426170440611e-8",
			scale:     7,
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			v := &VaultLending{
				VaultInfo:       VaultInfo{Asset: asset},
				LEVersion:       VaultVersionFixedPrecision,
				AssetsTotal:     test.available,
				AssetsAvailable: test.available,
				Scale:           test.scale,
			}
			raw := mustVaultNumber(test.raw, rules)
			got := CreditToPosteriorVaultScale(v, raw, state.RoundDownward, rules)
			want := mustVaultNumber(test.want, rules)
			if !got.Equal(want) {
				t.Fatalf("CreditToPosteriorVaultScale() = %s, want %s", got, want)
			}
			if got.Cmp(raw) > 0 {
				t.Fatalf("credit %s exceeds raw %s", got, raw)
			}
		})
	}
}

func TestCreditToPosteriorScale(t *testing.T) {
	rules := precisionRules(true)
	for _, tc := range []struct {
		name      string
		scale     uint8
		reference string
		raw       string
		mode      state.RoundingMode
		want      string
	}{
		{"floors to the base grid", 6, "100", "12345678e-7", state.RoundDownward, "1234567e-6"},
		{"floors the sum across a power of ten", 6, "9999999999999999e-6", "11e-6", state.RoundDownward, "11e-6"},
		{"keeps the exact raw amount in the sum", 6, "9e-6", "12345678901234561e-6", state.RoundDownward, "1234567890123456e-5"},
		{"floors a twenty-digit sum", 6, "1234567890123456e-6", "9996e-10", state.RoundDownward, "0"},
		{"floors the credit to sixteen digits", 7, "4218667505995833e-10", "4004426170440612e-8", state.RoundDownward, "4004426170440611e-8"},
		{"is not negative just under a power of ten", 10, "9999999999999999e-10", "9970000001e-20", state.RoundDownward, "0"},
		{"rounds an amount far below one unit up", 10, "9999999999999999e1", "1e-20", state.RoundUpward, "10"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := &VaultLending{
				VaultInfo: VaultInfo{Asset: tx.Asset{Currency: "USD", Issuer: "rHb9CJAWyB4rj91VRWn96DkukG4bwdtyTh"}},
				LEVersion: VaultVersionFixedPrecision,
				Scale:     tc.scale,
			}
			got := CreditToPosteriorScale(v, mustVaultNumber(tc.reference, rules), mustVaultNumber(tc.raw, rules), tc.mode, rules)
			if want := mustVaultNumber(tc.want, rules); got.Cmp(want) != 0 {
				t.Fatalf("CreditToPosteriorScale() = %s, want %s", got, want)
			}
		})
	}
}

func TestCheckOptionalVaultInflowAtOpenLimit(t *testing.T) {
	rules := precisionRules(true)
	xrp := tx.Asset{Currency: "XRP"}
	mpt := tx.Asset{MPTIssuanceID: "000000010000000000000000000000000000000000000001"}
	iou := tx.Asset{Currency: "USD", Issuer: "rHb9CJAWyB4rj91VRWn96DkukG4bwdtyTh"}
	for _, tc := range []struct {
		name      string
		asset     tx.Asset
		version   uint8
		scale     uint8
		available string
		yield     string
		inflow    string
		want      ter.Result
	}{
		{"IOU full, no inflow", iou, VaultVersionFixedPrecision, 10, "9e5", "", "0", ter.TesSUCCESS},
		{"IOU full, one unit", iou, VaultVersionFixedPrecision, 10, "9e5", "", "1e-10", ter.TecLIMIT_EXCEEDED},
		{"XRP full, no inflow", xrp, VaultVersionFixedPrecision, 0, "9e15", "", "0", ter.TesSUCCESS},
		{"XRP full, one drop", xrp, VaultVersionFixedPrecision, 0, "9e15", "", "1", ter.TecLIMIT_EXCEEDED},
		{"MPT up to the limit", mpt, VaultVersionFixedPrecision, 0, "8999999999999999", "", "1", ter.TesSUCCESS},
		{"MPT full, one unit", mpt, VaultVersionFixedPrecision, 0, "9e15", "", "1", ter.TecLIMIT_EXCEEDED},
		{"IOU onto a coarser grid", iou, VaultVersionFixedPrecision, 6, "9999999999999999e-6", "", "21e-6", ter.TecLIMIT_EXCEEDED},
		{"IOU up to the limit", iou, VaultVersionFixedPrecision, 6, "8999999999", "", "1", ter.TesSUCCESS},
		{"IOU past the limit with yield", iou, VaultVersionFixedPrecision, 6, "8999999999", "1", "1", ter.TecLIMIT_EXCEEDED},
		{"cash basis", iou, VaultVersionCashBasis, 10, "10e5", "", "1e-10", ter.TesSUCCESS},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := &VaultLending{
				VaultInfo:       VaultInfo{Asset: tc.asset},
				LEVersion:       tc.version,
				Scale:           tc.scale,
				AssetsTotal:     tc.available,
				AssetsAvailable: tc.available,
				YieldUnrealized: tc.yield,
			}
			if got := CheckOptionalVaultInflow(v, mustVaultNumber(tc.inflow, rules), rules); got != tc.want {
				t.Fatalf("CheckOptionalVaultInflow() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestCheckOptionalVaultInflowAboveAssetRange(t *testing.T) {
	rules := precisionRules(true)
	xrp := tx.Asset{Currency: "XRP"}
	mpt := tx.Asset{MPTIssuanceID: "000000010000000000000000000000000000000000000001"}
	const mptToMaximum = 8_872_036_854_775_807
	for _, tc := range []struct {
		name      string
		asset     tx.Asset
		available string
		inflows   []int64
	}{
		{"XRP", xrp, "95e15", []int64{500_000_000_000_000, 500_000_000_000_001, 1_000_000_000_000_000}},
		{"MPT", mpt, "921e16", []int64{
			mptToMaximum - 1, mptToMaximum, mptToMaximum + 1, mptToMaximum + 2, mptToMaximum + 5, mptToMaximum + 10,
			10_000_000_000_000_000,
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := &VaultLending{
				VaultInfo:       VaultInfo{Asset: tc.asset},
				LEVersion:       VaultVersionFixedPrecision,
				AssetsAvailable: tc.available,
				AssetsDeployed:  "45e14",
			}
			for _, inflow := range tc.inflows {
				amount := state.NewXRPLNumberScaled(inflow, 0, vaultNumberScale(rules), state.RoundToNearest)
				if got := CheckOptionalVaultInflow(v, amount, rules); got != ter.TecLIMIT_EXCEEDED {
					t.Errorf("CheckOptionalVaultInflow(%d) = %v, want tecLIMIT_EXCEEDED", inflow, got)
				}
			}
		})
	}
}

func TestUpdateVaultFixedBalancesAtAssetRange(t *testing.T) {
	rules := precisionRules(true)
	xrp := tx.Asset{Currency: "XRP"}
	const (
		xrpToMaximum = 1_500_000_000_000_000
		mptToMaximum = 8_872_036_854_775_807
	)
	for _, tc := range []struct {
		name      string
		mpt       bool
		available string
		inflow    int64
		total     string
		want      ter.Result
	}{
		{"XRP at the maximum", false, "94e15", xrpToMaximum, "100000000000000000", ter.TesSUCCESS},
		{"XRP above the maximum", false, "94e15", xrpToMaximum + 1, "", ter.TecLIMIT_EXCEEDED},
		{"XRP far above the maximum", false, "95e15", 1_000_000_000_000_000, "", ter.TecLIMIT_EXCEEDED},
		{"MPT at the maximum", true, "921e16", mptToMaximum, "9223372036854775807", ter.TesSUCCESS},
		{"MPT above the maximum", true, "921e16", mptToMaximum + 10, "", ter.TecLIMIT_EXCEEDED},
		{"MPT far above the maximum", true, "921e16", 10_000_000_000_000_000, "", ter.TecLIMIT_EXCEEDED},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vd := &vaultData{
				Owner: [20]byte{1}, Account: [20]byte{2}, LEVersion: VaultVersionFixedPrecision,
				Asset: xrp, AssetIsMPT: tc.mpt, AssetMPTID: keylet.MakeMPTID(1, [20]byte{3}),
				AssetsAvailable: tc.available, AssetsDeployed: "45e14",
			}
			before, err := serializeVaultForRules(vd, rules)
			if err != nil {
				t.Fatal(err)
			}
			view, key := newMPTArmsView(), keylet.VaultByID([32]byte{4})
			view.data[key.Key] = before
			zero := zeroNumberForRules(rules)
			cash := state.NewXRPLNumberScaled(tc.inflow, 0, vaultNumberScale(rules), state.RoundToNearest)

			got := UpdateVaultFixedBalances(buildArmsCtx(t, view, [20]byte{1}, rules), key, cash, zero, zero, zero)
			if got != tc.want {
				t.Fatalf("UpdateVaultFixedBalances() = %v, want %v", got, tc.want)
			}
			if got != ter.TesSUCCESS {
				if !bytes.Equal(view.data[key.Key], before) {
					t.Fatal("a refused change was written")
				}
				return
			}
			after, err := readVault(view, key)
			if err != nil {
				t.Fatal(err)
			}
			if total := mustVaultNumber(after.AssetsTotal, rules); total.Cmp(mustVaultNumber(tc.total, rules)) != 0 {
				t.Fatalf("AssetsTotal = %s, want %s", total, tc.total)
			}
		})
	}
}

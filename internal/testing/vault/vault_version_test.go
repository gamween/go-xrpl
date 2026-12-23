package vault_test

import (
	"testing"

	"github.com/LeJamon/go-xrpl/internal/ledger/state"
	jtx "github.com/LeJamon/go-xrpl/internal/testing"
	"github.com/LeJamon/go-xrpl/internal/tx"
	"github.com/LeJamon/go-xrpl/internal/tx/ter"
	"github.com/LeJamon/go-xrpl/internal/tx/vault"
	"github.com/LeJamon/go-xrpl/keylet"
	"github.com/LeJamon/go-xrpl/ledger/entry"
	"github.com/stretchr/testify/require"
)

var (
	fixedPrecisionByFix     = map[string]bool{"fixLendingProtocolV1_2": true, "LendingProtocolV1_3": false}
	fixedPrecisionByFeature = map[string]bool{"fixLendingProtocolV1_2": false, "LendingProtocolV1_3": true}
)

func newVaultEnvWith(t *testing.T, amendments map[string]bool) *jtx.TestEnv {
	t.Helper()
	env := newVaultEnv(t)
	setAmendments(env, amendments)
	return env
}

func setAmendments(env *jtx.TestEnv, amendments map[string]bool) {
	for name, enabled := range amendments {
		if enabled {
			env.EnableFeature(name)
		} else {
			env.DisableFeature(name)
		}
	}
	env.Close()
}

func readVaultEntry(t *testing.T, env *jtx.TestEnv, key keylet.Keylet) *entry.Vault {
	t.Helper()
	raw, err := env.LedgerEntry(key)
	require.NoError(t, err)
	decoded := new(entry.Vault)
	require.NoError(t, decoded.Decode(raw))
	return decoded
}

func requireVaultVersion(t *testing.T, env *jtx.TestEnv, key keylet.Keylet, want uint8) {
	t.Helper()
	decoded := readVaultEntry(t, env, key)
	require.Equal(t, want != 0, decoded.HasLEVersion())
	if want != 0 {
		got, err := decoded.GetLEVersion()
		require.NoError(t, err)
		require.Equal(t, want, got)
	}
	if want != vault.VaultVersionFixedPrecision {
		require.False(t, decoded.HasYieldUnrealized())
		require.False(t, decoded.HasAssetsDeployed())
	}
}

func TestVaultCreateVersionAndScaleFollowAmendments(t *testing.T) {
	const fixedMaximum, legacyMaximum = uint8(10), uint8(18)
	cases := []struct {
		name       string
		amendments map[string]bool
		version    uint8
		maximum    uint8
	}{
		{"fixLendingProtocolV1_2", fixedPrecisionByFix, vault.VaultVersionFixedPrecision, fixedMaximum},
		{"LendingProtocolV1_3", fixedPrecisionByFeature, vault.VaultVersionFixedPrecision, fixedMaximum},
		{"neither", nil, vault.VaultVersionCashBasis, legacyMaximum},
		{
			"without fixCleanup3_4_0",
			map[string]bool{"fixLendingProtocolV1_2": true, "fixCleanup3_4_0": false},
			vault.VaultVersionCashBasis, legacyMaximum,
		},
		{
			"without LendingProtocolV1_1",
			map[string]bool{"fixLendingProtocolV1_2": true, "LendingProtocolV1_1": false},
			0, legacyMaximum,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			env := newVaultEnvWith(t, c.amendments)
			issuer := jtx.NewAccount("issuer")
			owner := jtx.NewAccount("owner")
			env.Fund(issuer, owner)
			key := keylet.Vault(owner.AccountID(), env.Seq(owner))
			submit := func(scale uint8) jtx.TxResult {
				create := vault.NewVaultCreate(owner.Address, tx.Asset{Currency: "USD", Issuer: issuer.Address})
				create.Common.Fee = createFee
				create.Scale = &scale
				return env.Submit(create)
			}

			require.Equal(t, ter.TemMALFORMED.String(), submit(c.maximum+1).Code)
			require.False(t, env.LedgerEntryExists(key))

			jtx.RequireTxSuccess(t, submit(c.maximum))
			requireVaultVersion(t, env, key, c.version)
		})
	}
}

func TestVaultCreateWithoutLendingV11RejectsVaultKind(t *testing.T) {
	env := newVaultEnvWith(t, map[string]bool{"fixLendingProtocolV1_2": true, "LendingProtocolV1_1": false})
	owner := jtx.NewAccount("owner")
	env.Fund(owner)

	key := keylet.Vault(owner.AccountID(), env.Seq(owner))
	kind := vault.VaultKindOpenEnded
	create := vault.NewVaultCreate(owner.Address, tx.Asset{Currency: "XRP"})
	create.Common.Fee = createFee
	create.VaultKind = &kind
	require.Equal(t, ter.TemDISABLED.String(), env.Submit(create).Code)
	require.False(t, env.LedgerEntryExists(key))
}

func TestExistingCashBasisVaultDoesNotMigrate(t *testing.T) {
	for _, name := range []string{"fixLendingProtocolV1_2", "LendingProtocolV1_3"} {
		t.Run(name, func(t *testing.T) {
			const deposit = "9999999999999999"
			env := newVaultEnv(t)
			issuer := jtx.NewAccount("issuer")
			owner := jtx.NewAccount("owner")
			env.Fund(issuer, owner)
			amount := state.NewIssuedAmountFromValue(9_999_999_999_999_999, 0, "USD", issuer.Address)
			env.Trust(owner, state.NewIssuedAmountFromValue(2, 16, "USD", issuer.Address))
			env.PayIOU(issuer, owner, issuer, "USD", 9_999_999_999_999_999)

			key := keylet.Vault(owner.AccountID(), env.Seq(owner))
			scale := uint8(0)
			create := vault.NewVaultCreate(owner.Address, tx.Asset{Currency: "USD", Issuer: issuer.Address})
			create.Common.Fee = createFee
			create.Scale = &scale
			jtx.RequireTxSuccess(t, env.Submit(create))
			requireVaultVersion(t, env, key, vault.VaultVersionCashBasis)

			setAmendments(env, map[string]bool{name: true})
			jtx.RequireTxSuccess(t, env.Submit(vault.NewVaultDeposit(owner.Address, vaultIDFromKey(key), amount)))
			requireVaultVersion(t, env, key, vault.VaultVersionCashBasis)
			info, err := vault.ReadVaultLending(env.Ledger(), key)
			require.NoError(t, err)
			require.Equal(t, deposit, info.AssetsTotal)
		})
	}
}

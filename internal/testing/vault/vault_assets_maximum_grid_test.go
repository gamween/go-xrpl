package vault_test

import (
	"strings"
	"testing"

	jtx "github.com/LeJamon/go-xrpl/internal/testing"
	"github.com/LeJamon/go-xrpl/internal/tx"
	"github.com/LeJamon/go-xrpl/internal/tx/ter"
	"github.com/LeJamon/go-xrpl/internal/tx/vault"
	"github.com/LeJamon/go-xrpl/keylet"
	"github.com/stretchr/testify/require"
)

func submitVaultSetMaximum(env *jtx.TestEnv, owner *jtx.Account, key keylet.Keylet, maximum string) string {
	set := vault.NewVaultSet(owner.Address, vaultIDFromKey(key))
	set.AssetsMaximum = &maximum
	return env.Submit(set).Code
}

func TestVaultSetAssetsMaximumGridFollowsAmendments(t *testing.T) {
	const (
		seventeenDigits = "1234567890123456.7"
		offGrid         = "1.0000001"
		onGrid          = "1.000001"
	)
	success, precision := ter.TesSUCCESS.String(), ter.TecPRECISION_LOSS.String()
	cases := []struct {
		name            string
		create          map[string]bool
		set             map[string]bool
		version         uint8
		seventeenDigits string
		offGrid         string
	}{
		{
			name: "FixedPrecision with fixLendingProtocolV1_2", create: fixedPrecisionByFix,
			version: vault.VaultVersionFixedPrecision, seventeenDigits: precision, offGrid: precision,
		},
		{
			name: "FixedPrecision with LendingProtocolV1_3", create: fixedPrecisionByFeature,
			version: vault.VaultVersionFixedPrecision, seventeenDigits: precision, offGrid: precision,
		},
		{
			name: "FixedPrecision without either", create: fixedPrecisionByFix,
			set:     map[string]bool{"fixLendingProtocolV1_2": false},
			version: vault.VaultVersionFixedPrecision, seventeenDigits: success, offGrid: success,
		},
		{
			name:    "CashBasis without either",
			version: vault.VaultVersionCashBasis, seventeenDigits: success, offGrid: success,
		},
		{
			name: "CashBasis with fixLendingProtocolV1_2", set: fixedPrecisionByFix,
			version: vault.VaultVersionCashBasis, seventeenDigits: success, offGrid: success,
		},
		{
			name: "CashBasis with LendingProtocolV1_3", set: fixedPrecisionByFeature,
			version: vault.VaultVersionCashBasis, seventeenDigits: precision, offGrid: success,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			env := newVaultEnvWith(t, c.create)
			issuer := jtx.NewAccount("issuer")
			owner := jtx.NewAccount("owner")
			env.Fund(issuer, owner)
			usd := tx.Asset{Currency: "USD", Issuer: issuer.Address}
			result, key := submitVaultCreateWithMaximum(env, owner, usd, "1000")
			jtx.RequireTxSuccess(t, result)
			setAmendments(env, c.set)
			requireVaultVersion(t, env, key, c.version)

			for _, set := range []struct{ maximum, want string }{
				{seventeenDigits, c.seventeenDigits},
				{offGrid, c.offGrid},
			} {
				before := readVaultEntry(t, env, key)
				require.Equal(t, set.want, submitVaultSetMaximum(env, owner, key, set.maximum), "AssetsMaximum %s", set.maximum)
				if set.want != success {
					require.Equal(t, before, readVaultEntry(t, env, key))
				}
			}
			require.Equal(t, success, submitVaultSetMaximum(env, owner, key, onGrid))
			requireAssetsMaximum(t, env, key, onGrid)
		})
	}
}

func TestVaultSetReplacesOffGridAssetsMaximum(t *testing.T) {
	const offGrid = "10.0000001"
	env := newVaultEnv(t)
	issuer := jtx.NewAccount("issuer")
	owner := jtx.NewAccount("owner")
	env.Fund(issuer, owner)
	usd := func(value float64) tx.Amount {
		return tx.NewIssuedAmountFromFloat64(value, "USD", issuer.Address)
	}
	env.Trust(owner, usd(1_000))
	env.PayIOU(issuer, owner, issuer, "USD", 1_000)

	key := keylet.Vault(owner.AccountID(), env.Seq(owner))
	scale, maximum := uint8(0), offGrid
	create := vault.NewVaultCreate(owner.Address, tx.Asset{Currency: "USD", Issuer: issuer.Address})
	create.Common.Fee = createFee
	create.Scale = &scale
	create.AssetsMaximum = &maximum
	jtx.RequireTxSuccess(t, env.Submit(create))
	deposit := func(value float64) jtx.TxResult {
		return env.Submit(vault.NewVaultDeposit(owner.Address, vaultIDFromKey(key), usd(value)))
	}
	jtx.RequireTxSuccess(t, deposit(1))

	setAmendments(env, map[string]bool{"fixLendingProtocolV1_2": true, "LendingProtocolV1_3": true})
	requireVaultVersion(t, env, key, vault.VaultVersionCashBasis)
	requireAssetsMaximum(t, env, key, offGrid)

	data := vault.NewVaultSet(owner.Address, vaultIDFromKey(key))
	data.Data = "AB"
	jtx.RequireTxSuccess(t, env.Submit(data))
	require.Equal(t, ter.TesSUCCESS.String(), submitVaultSetMaximum(env, owner, key, "5"))
	requireAssetsMaximum(t, env, key, "5")

	jtx.RequireTxSuccess(t, deposit(4))
	jtx.RequireTxClaimed(t, deposit(1), ter.TecLIMIT_EXCEEDED.String())
	info, err := vault.ReadVaultLending(env.Ledger(), key)
	require.NoError(t, err)
	require.Equal(t, "5", info.AssetsTotal)
}

func TestVaultSetChecksDomainBeforeAssetsMaximumGrid(t *testing.T) {
	env := newVaultEnvWith(t, fixedPrecisionByFix)
	issuer := jtx.NewAccount("issuer")
	owner := jtx.NewAccount("owner")
	env.Fund(issuer, owner)
	for _, c := range []struct {
		name  string
		flags uint32
		want  ter.Result
	}{
		{"public vault", 0, ter.TecNO_PERMISSION},
		{"missing domain", vault.VaultFlagPrivate, ter.TecOBJECT_NOT_FOUND},
	} {
		t.Run(c.name, func(t *testing.T) {
			key := keylet.Vault(owner.AccountID(), env.Seq(owner))
			create := vault.NewVaultCreate(owner.Address, tx.Asset{Currency: "USD", Issuer: issuer.Address})
			create.Common.Fee = createFee
			create.SetFlags(c.flags)
			jtx.RequireTxSuccess(t, env.Submit(create))

			offGrid := "1.0000001"
			set := vault.NewVaultSet(owner.Address, vaultIDFromKey(key))
			set.AssetsMaximum = &offGrid
			set.DomainID = strings.Repeat("AB", 32)
			jtx.RequireTxClaimed(t, env.Submit(set), c.want.String())
		})
	}
}

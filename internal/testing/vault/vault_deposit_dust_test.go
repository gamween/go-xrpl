package vault_test

import (
	"fmt"
	"testing"

	"github.com/LeJamon/go-xrpl/internal/ledger/state"
	jtx "github.com/LeJamon/go-xrpl/internal/testing"
	"github.com/LeJamon/go-xrpl/internal/tx"
	"github.com/LeJamon/go-xrpl/internal/tx/ter"
	"github.com/LeJamon/go-xrpl/internal/tx/vault"
	"github.com/LeJamon/go-xrpl/keylet"
	"github.com/stretchr/testify/require"
)

type powerOfTenDeposit struct {
	version    uint8
	withoutFix bool
	balance    float64
	scale      uint8
	mantissa   int64
	exponent   int
}

func (d powerOfTenDeposit) submit(t *testing.T) ter.Result {
	t.Helper()
	fixed := d.version == vault.VaultVersionFixedPrecision
	env := newVaultEnvWith(t, map[string]bool{
		"LendingProtocolV1_1":    d.version != 0,
		"LendingProtocolV1_3":    fixed && d.withoutFix,
		"fixLendingProtocolV1_2": fixed && !d.withoutFix,
	})
	issuer, owner, depositor := jtx.NewAccount("issuer"), jtx.NewAccount("owner"), jtx.NewAccount("depositor")
	usd := func(value float64) tx.Amount { return tx.NewIssuedAmountFromFloat64(value, "USD", issuer.Address) }
	env.Fund(issuer, owner, depositor)
	env.Close()
	env.Trust(owner, usd(1_000))
	env.Trust(depositor, usd(d.balance*10))
	env.PayIOU(issuer, owner, issuer, "USD", 1_000)
	env.PayIOU(issuer, depositor, issuer, "USD", d.balance)
	env.Close()

	create := vault.NewVaultCreate(owner.Address, tx.Asset{Currency: "USD", Issuer: issuer.Address})
	create.Common.Fee = createFee
	create.Scale = &d.scale
	key := keylet.Vault(owner.ID, env.Seq(owner))
	jtx.RequireTxSuccess(t, env.Submit(create))
	requireVaultVersion(t, env, key, d.version)
	setAmendments(env, map[string]bool{"fixLendingProtocolV1_2": !d.withoutFix})
	jtx.RequireTxSuccess(t, env.Submit(vault.NewVaultDeposit(owner.Address, vaultIDFromKey(key), usd(1_000))))

	before, beforeVault := env.IOUBalance(depositor, issuer, "USD"), readVaultEntry(t, env, key)
	amount := state.NewIssuedAmountFromValue(d.mantissa, d.exponent, "USD", issuer.Address)
	result := env.Submit(vault.NewVaultDeposit(depositor.Address, vaultIDFromKey(key), amount)).Result
	moved := env.IOUBalance(depositor, issuer, "USD").Compare(*before) != 0
	require.Equal(t, result == ter.TesSUCCESS, moved)
	if !moved {
		require.Equal(t, beforeVault, readVaultEntry(t, env, key))
	}
	return result
}

func TestVaultDepositTooSmallForPowerOfTenBalance(t *testing.T) {
	versions := map[string]uint8{
		"FixedPrecision": vault.VaultVersionFixedPrecision, "CashBasis": vault.VaultVersionCashBasis, "Legacy": 0,
	}
	for _, tc := range []struct {
		balance    float64
		scale      uint8
		mantissa   int64
		exponent   int
		withFix    ter.Result
		withoutFix ter.Result
	}{
		{1e9, 9, 545, -9, ter.TecPRECISION_LOSS, ter.TecINVARIANT_FAILED},
		{1e12, 6, 545, -6, ter.TecPRECISION_LOSS, ter.TecINVARIANT_FAILED},
		{1e10, 6, 4, -6, ter.TecPRECISION_LOSS, ter.TecPRECISION_LOSS},
		{1e10, 6, 5, -6, ter.TecPRECISION_LOSS, ter.TecPRECISION_LOSS},
		{1e10, 6, 6, -6, ter.TesSUCCESS, ter.TesSUCCESS},
	} {
		for name, version := range versions {
			for _, withoutFix := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%de%d of %g/fix %t", name, tc.mantissa, tc.exponent, tc.balance, !withoutFix), func(t *testing.T) {
					want := tc.withFix
					if withoutFix {
						want = tc.withoutFix
					}
					got := powerOfTenDeposit{version, withoutFix, tc.balance, tc.scale, tc.mantissa, tc.exponent}.submit(t)
					require.Equal(t, want, got)
				})
			}
		}
	}
}

func TestVaultDepositAcrossHalfUnitOfBalanceNeverFailsInvariant(t *testing.T) {
	for billionths := int64(490); billionths <= 560; billionths += 5 {
		t.Run(fmt.Sprintf("%d billionths", billionths), func(t *testing.T) {
			got := powerOfTenDeposit{
				version: vault.VaultVersionFixedPrecision, balance: 1e9, scale: 9, mantissa: billionths, exponent: -9,
			}.submit(t)
			require.Contains(t, []ter.Result{ter.TesSUCCESS, ter.TecPRECISION_LOSS}, got)
		})
	}
}

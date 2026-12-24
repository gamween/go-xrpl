package vault_test

import (
	"encoding/hex"
	"testing"

	"github.com/LeJamon/go-xrpl/internal/ledger/state"
	jtx "github.com/LeJamon/go-xrpl/internal/testing"
	"github.com/LeJamon/go-xrpl/internal/tx"
	"github.com/LeJamon/go-xrpl/internal/tx/ter"
	"github.com/LeJamon/go-xrpl/internal/tx/vault"
	"github.com/LeJamon/go-xrpl/keylet"
	"github.com/stretchr/testify/require"
)

func newOneToOneMPTVault(t *testing.T, amendments map[string]bool, deposit, spare int64) (*feeVaultFixture, fundedFeeVault) {
	t.Helper()
	f := newMPTFeeFixture(t, 0, true, true)
	setAmendments(f.env, amendments)
	f.token.Pay(f.issuer, f.other, deposit+spare-1_000)
	v := f.createFundedVault(f.other, deposit)
	requireVaultVersion(t, f.env, v.key, vault.VaultVersionFixedPrecision)
	f.requireShares(f.other, v, deposit)
	return f, v
}

func clawbackAssets(f *feeVaultFixture, v fundedFeeVault, units int64) jtx.TxResult {
	claw := vault.NewVaultClawback(f.issuer.Address, v.id, f.other.Address)
	amount := f.amount(units)
	claw.Amount = &amount
	return f.env.Submit(claw)
}

func TestVaultMovesRequestedAmountAtOneToOneSharePrice(t *testing.T) {
	const deposited, requested = int64(4_577_096_644_444_257), int64(5_005)
	operations := []struct {
		name   string
		sign   int64
		submit func(*feeVaultFixture, fundedFeeVault) jtx.TxResult
	}{
		{"deposit", 1, func(f *feeVaultFixture, v fundedFeeVault) jtx.TxResult {
			return f.env.Submit(vault.NewVaultDeposit(f.other.Address, v.id, f.amount(requested)))
		}},
		{"withdraw", -1, func(f *feeVaultFixture, v fundedFeeVault) jtx.TxResult {
			return f.env.Submit(vault.NewVaultWithdraw(f.other.Address, v.id, f.amount(requested)))
		}},
		{"clawback", -1, func(f *feeVaultFixture, v fundedFeeVault) jtx.TxResult {
			return clawbackAssets(f, v, requested)
		}},
	}
	for _, rules := range []struct {
		name       string
		amendments map[string]bool
		moved      int64
	}{
		{"with fixLendingProtocolV1_2", fixedPrecisionByFix, requested},
		{"without fixLendingProtocolV1_2", fixedPrecisionByFeature, requested - 1},
	} {
		for _, op := range operations {
			t.Run(rules.name+"/"+op.name, func(t *testing.T) {
				f, v := newOneToOneMPTVault(t, rules.amendments, deposited, requested)

				jtx.RequireTxSuccess(t, op.submit(f, v))
				want := deposited + op.sign*rules.moved
				require.Equal(t, want, f.mptBalance(v.account, f.token.IssuanceID()))
				f.requireShares(f.other, v, want)
			})
		}
	}
}

func TestVaultClawbackBeyondBalanceTakesEveryShare(t *testing.T) {
	const deposited, requested = int64(6_564_360_495), int64(6_564_364_663)
	for _, tc := range []struct {
		name       string
		amendments map[string]bool
		left       int64
	}{
		{"with fixLendingProtocolV1_2", fixedPrecisionByFix, 0},
		{"without fixLendingProtocolV1_2", fixedPrecisionByFeature, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, v := newOneToOneMPTVault(t, tc.amendments, deposited, 0)

			jtx.RequireTxSuccess(t, clawbackAssets(f, v, requested))
			require.Equal(t, tc.left, f.mptBalance(v.account, f.token.IssuanceID()))
			f.requireShares(f.other, v, tc.left)
		})
	}
}

func TestVaultWithdrawSharesWorthMoreThanXRPSupply(t *testing.T) {
	for _, tc := range []struct {
		name string
		fix  bool
		want ter.Result
	}{
		{"with fixLendingProtocolV1_2", true, ter.TecPATH_DRY},
		{"without fixLendingProtocolV1_2", false, ter.TefEXCEPTION},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newVaultEnvWith(t, map[string]bool{"fixLendingProtocolV1_2": tc.fix})
			owner, depositor := jtx.NewAccount("owner"), jtx.NewAccount("depositor")
			env.Fund(owner, depositor)
			key := keylet.Vault(owner.AccountID(), env.Seq(owner))
			create := vault.NewVaultCreate(owner.Address, tx.Asset{Currency: "XRP"})
			create.Common.Fee = createFee
			jtx.RequireTxSuccess(t, env.Submit(create))
			id := vaultIDFromKey(key)
			jtx.RequireTxSuccess(t, env.Submit(vault.NewVaultDeposit(depositor.Address, id, tx.NewXRPAmount(100_000_000))))

			before, err := vault.ReadVaultLending(env.Ledger(), key)
			require.NoError(t, err)
			shares := state.NewMPTAmountWithIssuanceID(int64(state.MaxNativeDrops)+1, "", hex.EncodeToString(before.ShareMPTID[:]))
			require.Equal(t, tc.want.String(), env.Submit(vault.NewVaultWithdraw(depositor.Address, id, shares)).Code)

			after, err := vault.ReadVaultLending(env.Ledger(), key)
			require.NoError(t, err)
			require.Equal(t, before, after)
			require.Equal(t, uint64(100_000_000), vaultShareBalance(t, env, before.ShareMPTID, depositor))
		})
	}
}

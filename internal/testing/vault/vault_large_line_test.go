package vault_test

import (
	"fmt"
	"testing"

	"github.com/LeJamon/go-xrpl/internal/ledger/state"
	jtx "github.com/LeJamon/go-xrpl/internal/testing"
	"github.com/LeJamon/go-xrpl/internal/testing/payment"
	"github.com/LeJamon/go-xrpl/internal/tx"
	"github.com/LeJamon/go-xrpl/internal/tx/vault"
	"github.com/LeJamon/go-xrpl/keylet"
	"github.com/stretchr/testify/require"
)

func TestVaultMovesRoundedTwiceOnLargeLine(t *testing.T) {
	type move struct {
		withdraw       bool
		value, balance int64
	}
	for _, tc := range []struct {
		name    string
		balance int64
		moves   []move
	}{
		{"withdraw 496 and receive 1000", 9_900_000_000_000_002, []move{
			{value: 1_000, balance: 9_900_000_000_000_001},
			{withdraw: true, value: 496, balance: 9_900_000_000_000_002},
		}},
		{"deposit 1504 for 1000", 9_900_000_000_000_003, []move{
			{value: 1_504, balance: 9_900_000_000_000_002},
		}},
	} {
		for _, fix := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/fix %t", tc.name, fix), func(t *testing.T) {
				env := newVaultEnvWith(t, map[string]bool{
					"LendingProtocolV1_1": true, "LendingProtocolV1_3": true, "fixLendingProtocolV1_2": fix,
				})
				issuer, owner, holder := jtx.NewAccount("issuer"), jtx.NewAccount("owner"), jtx.NewAccount("holder")
				amount := func(mantissa int64, exponent int) tx.Amount {
					return state.NewIssuedAmountFromValue(mantissa, exponent, "USD", issuer.Address)
				}
				usd := func(value int64) tx.Amount { return amount(value, 0) }
				env.Fund(issuer, owner, holder)
				env.Close()
				env.Trust(owner, amount(1, 19))
				env.Trust(holder, amount(1, 19))
				jtx.RequireTxSuccess(t, env.Submit(payment.PayIssued(issuer, owner, usd(2_000)).Build()))
				jtx.RequireTxSuccess(t, env.Submit(payment.PayIssued(issuer, holder, amount(tc.balance, 3)).Build()))
				env.Close()

				create := vault.NewVaultCreate(owner.Address, tx.Asset{Currency: "USD", Issuer: issuer.Address})
				create.Common.Fee = createFee
				key := keylet.Vault(owner.ID, env.Seq(owner))
				jtx.RequireTxSuccess(t, env.Submit(create))
				requireVaultVersion(t, env, key, vault.VaultVersionFixedPrecision)
				vaultID := vaultIDFromKey(key)
				jtx.RequireTxSuccess(t, env.Submit(vault.NewVaultDeposit(owner.Address, vaultID, usd(1_000))))

				for _, m := range tc.moves {
					var transaction tx.Transaction = vault.NewVaultDeposit(holder.Address, vaultID, usd(m.value))
					if m.withdraw {
						transaction = vault.NewVaultWithdraw(holder.Address, vaultID, usd(m.value))
					}
					jtx.RequireTxSuccess(t, env.Submit(transaction))
					require.Zero(t, env.IOUBalance(holder, issuer, "USD").Compare(amount(m.balance, 3)))
				}
			})
		}
	}
}

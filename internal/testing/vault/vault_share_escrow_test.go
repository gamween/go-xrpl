package vault_test

import (
	"testing"
	"time"

	jtx "github.com/LeJamon/go-xrpl/internal/testing"
	"github.com/LeJamon/go-xrpl/internal/testing/escrow"
	"github.com/LeJamon/go-xrpl/internal/tx"
	"github.com/LeJamon/go-xrpl/internal/tx/mpt"
	"github.com/LeJamon/go-xrpl/internal/tx/vault"
	"github.com/LeJamon/go-xrpl/keylet"
	"github.com/LeJamon/go-xrpl/ledger/entry"
	"github.com/stretchr/testify/require"
)

type shareEscrowFixture struct {
	*feeVaultFixture
	vault    fundedFeeVault
	issuance [24]byte
}

func newShareEscrowFixture(t *testing.T, fix bool) *shareEscrowFixture {
	t.Helper()
	f := newIOUFeeFixture(t, tx.TransferRateParity, true)
	setAmendments(f.env, map[string]bool{"fixLendingProtocolV1_2": fix})
	v := f.createFundedVault(f.owner, 100)
	jtx.RequireTxSuccess(t, f.env.Submit(mpt.NewMPTokenAuthorize(f.other.Address, v.shareID)))
	info, err := vault.ReadVaultInfo(f.env.Ledger(), v.key)
	require.NoError(t, err)
	return &shareEscrowFixture{feeVaultFixture: f, vault: v, issuance: info.ShareMPTID}
}

func (f *shareEscrowFixture) builder(shares int64) *escrow.EscrowCreateBuilder {
	return escrow.EscrowCreate(f.owner, f.other, 0).
		MPTAmount(f.vault.shares(shares)).
		Condition(escrow.TestCondition1()).
		Fee(f.env.BaseFee() * 150)
}

func (f *shareEscrowFixture) requireHolding(holder *jtx.Account, amount, locked uint64) {
	f.t.Helper()
	holding := vaultShareHolding(f.t, f.env, f.issuance, holder)
	require.Equal(f.t, amount, holding.MPTAmount)
	var got uint64
	if holding.LockedAmount != nil {
		got = *holding.LockedAmount
	}
	require.Equal(f.t, locked, got)
}

func TestVaultSharesAreNotEscrowable(t *testing.T) {
	f := newShareEscrowFixture(t, true)
	flags := vaultShareIssuance(t, f.env, f.issuance).Flags
	require.Equal(t, entry.LsfMPTCanTrade|entry.LsfMPTCanTransfer, flags)

	held := vaultShareBalance(t, f.env, f.issuance, f.owner)
	result := f.env.Submit(f.builder(int64(held / 2)).FinishTime(f.env.Now().Add(time.Second)).Build())
	jtx.RequireTxClaimed(t, result, jtx.TecNO_PERMISSION)
	f.requireHolding(f.owner, held, 0)
}

func TestVaultSharesEscrowedBeforeFixStillSettle(t *testing.T) {
	const finished, cancelled = 300, 200
	f := newShareEscrowFixture(t, false)
	env := f.env
	canEscrow := entry.LsfMPTCanEscrow | entry.LsfMPTCanTrade | entry.LsfMPTCanTransfer
	require.Equal(t, canEscrow, vaultShareIssuance(t, env, f.issuance).Flags)
	held := vaultShareBalance(t, env, f.issuance, f.owner)

	finishSeq := env.Seq(f.owner)
	jtx.RequireTxSuccess(t, env.Submit(f.builder(finished).FinishTime(env.Now().Add(time.Second)).Build()))
	cancelSeq := env.Seq(f.owner)
	jtx.RequireTxSuccess(t, env.Submit(f.builder(cancelled).CancelTime(env.Now().Add(time.Second)).Build()))
	env.Close()
	f.requireHolding(f.owner, held-finished-cancelled, finished+cancelled)

	setAmendments(env, map[string]bool{"fixLendingProtocolV1_2": true})
	require.Equal(t, canEscrow, vaultShareIssuance(t, env, f.issuance).Flags)
	result := env.Submit(f.builder(100).FinishTime(env.Now().Add(time.Second)).Build())
	jtx.RequireTxClaimed(t, result, jtx.TecNO_PERMISSION)
	f.requireHolding(f.owner, held-finished-cancelled, finished+cancelled)

	jtx.RequireTxSuccess(t, env.Submit(escrow.EscrowFinish(f.other, f.owner, finishSeq).
		Condition(escrow.TestCondition1()).
		Fulfillment(escrow.TestFulfillment1()).
		Fee(env.BaseFee()*150).
		Build()))
	jtx.RequireTxSuccess(t, env.Submit(escrow.EscrowCancel(f.other, f.owner, cancelSeq).Build()))
	f.requireHolding(f.owner, held-finished, 0)
	f.requireHolding(f.other, finished, 0)
	for _, seq := range []uint32{finishSeq, cancelSeq} {
		require.False(t, env.LedgerEntryExists(keylet.Escrow(f.owner.AccountID(), seq)))
	}

	for _, holder := range []*jtx.Account{f.owner, f.other} {
		jtx.RequireTxSuccess(t, env.Submit(vault.NewVaultClawback(f.issuer.Address, f.vault.id, holder.Address)))
	}
	require.Zero(t, vaultShareIssuance(t, env, f.issuance).OutstandingAmount)
	total, available := f.vaultNumbers(f.vault)
	require.Zero(t, total)
	require.Zero(t, available)
}

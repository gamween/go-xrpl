package batch

import (
	"testing"

	jtx "github.com/LeJamon/go-xrpl/internal/testing"
	"github.com/LeJamon/go-xrpl/internal/testing/offer"
	"github.com/LeJamon/go-xrpl/internal/testing/payment"
	"github.com/LeJamon/go-xrpl/internal/tx"
	batchtx "github.com/LeJamon/go-xrpl/internal/tx/batch"
	"github.com/LeJamon/go-xrpl/internal/tx/ter"
	"github.com/LeJamon/go-xrpl/keylet"
	"github.com/stretchr/testify/require"
)

func TestInnerTecKeepsUnfundedOfferRemovalWithTheBatch(t *testing.T) {
	for _, tc := range []struct {
		name    string
		mode    uint32
		inner   []ter.Result
		deleted bool
	}{
		{name: "independent", mode: batchtx.BatchFlagIndependent, inner: []ter.Result{ter.TecPATH_PARTIAL, ter.TesSUCCESS}, deleted: true},
		{name: "all or nothing", mode: batchtx.BatchFlagAllOrNothing},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newBatchEnv(t)
			env.EnableFeature("fixCleanup3_5_1")
			gw, alice, bob, dan := jtx.NewAccount("gw"), jtx.NewAccount("alice"), jtx.NewAccount("bob"), jtx.NewAccount("dan")
			env.Fund(gw, alice, bob, dan)
			env.Close()
			usd := func(value float64) tx.Amount { return jtx.USD(gw, value) }
			for _, account := range []*jtx.Account{alice, bob, dan} {
				env.Trust(account, usd(100))
			}
			submit := func(txn tx.Transaction) {
				t.Helper()
				jtx.RequireTxSuccess(t, env.Submit(txn))
			}
			submit(payment.PayIssued(gw, dan, usd(10)).Build())
			unfunded := keylet.Offer(dan.ID, env.Seq(dan))
			submit(offer.OfferCreate(dan, jtx.XRPTxAmountFromXRP(9), usd(10)).Build())
			submit(payment.PayIssued(dan, gw, usd(10)).Build())
			submit(offer.OfferCreate(gw, jtx.XRPTxAmountFromXRP(5), usd(5)).Build())
			env.Close()

			sequence := env.Seq(alice)
			belowDeliverMin := payment.PayIssued(alice, bob, usd(20)).
				SendMax(jtx.XRPTxAmountFromXRP(20)).
				PartialPayment().
				DeliverMin(usd(15)).
				BuildPayment()
			belowDeliverMin.Fee = "0"
			belowDeliverMin.SetSequence(sequence + 1)
			belowDeliverMin.SetFlags(belowDeliverMin.GetFlags() | tx.TfInnerBatchTxn)

			batch := NewBatchBuilder(alice, sequence, CalcBatchFeeFromEnv(env, 0, 2), tc.mode).
				AddInnerTx(belowDeliverMin).
				AddInnerTx(MakeInnerPaymentXRP(alice, bob, 1, sequence+2)).
				MustBuild()
			result := env.Submit(batch)
			jtx.RequireTxSuccess(t, result)
			env.Close()

			requireBatchLedgerData(t, env, batch, result, tc.inner...)
			require.Equal(t, !tc.deleted, env.LedgerEntryExists(unfunded), "dan's unfunded offer in the ledger")
		})
	}
}

package payment

import (
	"testing"

	jtx "github.com/LeJamon/go-xrpl/internal/testing"
	"github.com/LeJamon/go-xrpl/internal/testing/offer"
	"github.com/LeJamon/go-xrpl/internal/testing/trustset"
	"github.com/LeJamon/go-xrpl/internal/tx"
	"github.com/LeJamon/go-xrpl/internal/tx/applystate"
	paymenttx "github.com/LeJamon/go-xrpl/internal/tx/payment"
	"github.com/LeJamon/go-xrpl/internal/tx/ter"
	"github.com/LeJamon/go-xrpl/keylet"
	"github.com/stretchr/testify/require"
)

func TestFlowRecordsEveryUnfundedOfferItRemoves(t *testing.T) {
	env := jtx.NewTestEnv(t)
	gw := jtx.NewAccount("gw")
	alice := jtx.NewAccount("alice")
	bob := jtx.NewAccount("bob")
	carol := jtx.NewAccount("carol")
	dan := jtx.NewAccount("dan")
	erin := jtx.NewAccount("erin")
	env.Fund(gw, alice, bob, carol, dan, erin)
	env.Close()

	iou := func(currency string, amount int64) tx.Amount {
		return tx.NewIssuedAmount(amount, 0, currency, gw.Address)
	}
	submit := func(txn tx.Transaction) {
		t.Helper()
		jtx.RequireTxSuccess(t, env.Submit(txn))
	}
	createOffer := func(owner *jtx.Account, takerPays, takerGets tx.Amount) keylet.Keylet {
		t.Helper()
		key := keylet.Offer(owner.ID, env.Seq(owner))
		submit(offer.OfferCreate(owner, takerPays, takerGets).Build())
		return key
	}

	for _, account := range []*jtx.Account{alice, bob, carol, dan} {
		submit(trustset.TrustSet(account, iou("USD", 1000)).Build())
	}
	for _, account := range []*jtx.Account{alice, bob} {
		submit(trustset.TrustSet(account, iou("BTC", 1000)).Build())
	}
	for _, account := range []*jtx.Account{bob, erin} {
		submit(trustset.TrustSet(account, iou("EUR", 1000)).Build())
	}
	submit(PayIssued(gw, alice, iou("BTC", 100)).Build())
	submit(PayIssued(gw, bob, iou("USD", 100)).Build())
	submit(PayIssued(gw, dan, iou("USD", 10)).Build())
	submit(PayIssued(gw, erin, iou("EUR", 10)).Build())
	env.Close()

	danOffer := createOffer(dan, iou("BTC", 9), iou("USD", 10))
	erinOffer := createOffer(erin, iou("BTC", 1), iou("EUR", 10))
	bobOffer := createOffer(bob, iou("BTC", 50), iou("USD", 50))
	createOffer(bob, iou("EUR", 10), iou("USD", 10))
	env.Close()

	submit(PayIssued(dan, gw, iou("USD", 10)).Build())
	submit(PayIssued(erin, gw, iou("EUR", 10)).Build())
	env.Close()

	table := applystate.NewApplyStateTable(env.Ledger(), [32]byte{1}, env.LedgerSeq(), env.Rules())
	sendMax := iou("BTC", 10)
	result := paymenttx.RippleCalculate(
		paymenttx.NewPaymentSandbox(table),
		alice.ID,
		carol.ID,
		iou("USD", 10),
		&sendMax,
		[][]paymenttx.PathStep{
			{{Currency: "USD", Issuer: gw.Address}},
			{{Currency: "EUR", Issuer: gw.Address}, {Currency: "USD", Issuer: gw.Address}},
		},
		false,
		false,
		false,
		[32]byte{1},
		env.LedgerSeq(),
	)
	require.Equal(t, ter.TesSUCCESS, result.Result)
	require.NoError(t, result.Sandbox.ApplyToView(table))

	for _, tc := range []struct {
		name string
		key  keylet.Keylet
		want bool
	}{
		{"dan", danOffer, false},
		{"erin", erinOffer, false},
		{"bob", bobOffer, true},
	} {
		exists, err := table.Exists(tc.key)
		require.NoError(t, err)
		require.Equal(t, tc.want, exists, "%s's offer in the view", tc.name)
	}
	require.ElementsMatch(t, [][32]byte{danOffer.Key, erinOffer.Key}, table.PersistentKeys())
}

func TestFlowCrossDoesNotRecordTheTakersLiveOffer(t *testing.T) {
	env := jtx.NewTestEnv(t)
	gw := jtx.NewAccount("gw")
	alice := jtx.NewAccount("alice")
	bob := jtx.NewAccount("bob")
	dan := jtx.NewAccount("dan")
	env.Fund(gw, alice, bob, dan)
	env.Close()

	usd := func(amount int64) tx.Amount { return tx.NewIssuedAmount(amount, 0, "USD", gw.Address) }
	submit := func(txn tx.Transaction) {
		t.Helper()
		jtx.RequireTxSuccess(t, env.Submit(txn))
	}
	sell := func(owner *jtx.Account, xrp float64) keylet.Keylet {
		t.Helper()
		key := keylet.Offer(owner.ID, env.Seq(owner))
		submit(offer.OfferCreate(owner, jtx.XRPTxAmountFromXRP(xrp), usd(10)).Build())
		return key
	}
	for _, account := range []*jtx.Account{alice, bob, dan} {
		submit(trustset.TrustSet(account, usd(1000)).Build())
		submit(PayIssued(gw, account, usd(10)).Build())
	}
	env.Close()
	danOffer, aliceOffer := sell(dan, 7), sell(alice, 8)
	sell(bob, 9)
	submit(PayIssued(dan, gw, usd(10)).Build())
	env.Close()

	table := applystate.NewApplyStateTable(env.Ledger(), [32]byte{1}, env.LedgerSeq(), env.Rules())
	sandbox := paymenttx.NewPaymentSandbox(table)
	result := paymenttx.FlowCross(sandbox, alice.ID, jtx.XRPTxAmountFromXRP(10), usd(10),
		[32]byte{1}, env.LedgerSeq(), paymenttx.FlowCrossParams{FixFillOrKill: true})
	require.Equal(t, ter.TesSUCCESS, result.Result)
	require.False(t, result.TakerGot.IsZero(), "alice crosses bob's offer")
	require.NoError(t, result.Sandbox.ApplyToView(sandbox))
	require.NoError(t, sandbox.ApplyToView(table))

	exists, err := table.Exists(aliceOffer)
	require.NoError(t, err)
	require.False(t, exists, "alice's crossed offer in the view")
	require.Equal(t, [][32]byte{danOffer.Key}, table.PersistentKeys())
}

package offer

import (
	"fmt"
	"testing"

	jtx "github.com/LeJamon/go-xrpl/internal/testing"
	"github.com/LeJamon/go-xrpl/internal/testing/payment"
	"github.com/LeJamon/go-xrpl/internal/tx"
	paymenttx "github.com/LeJamon/go-xrpl/internal/tx/payment"
	"github.com/LeJamon/go-xrpl/keylet"
	"github.com/stretchr/testify/require"
)

type persistentDeleteFixture struct {
	t                       *testing.T
	env                     *jtx.TestEnv
	gw, alice, bob, dan, ed *jtx.Account
	usd, eur, xrp           func(float64) tx.Amount
}

func forEachCleanup351(t *testing.T, run func(f *persistentDeleteFixture, fix351 bool)) {
	t.Helper()
	for _, fix351 := range []bool{false, true} {
		t.Run(fmt.Sprintf("fixCleanup3_5_1=%t", fix351), func(t *testing.T) {
			f := &persistentDeleteFixture{
				t:     t,
				env:   jtx.NewTestEnvBacked(t),
				gw:    jtx.NewAccount("gw"),
				alice: jtx.NewAccount("alice"),
				bob:   jtx.NewAccount("bob"),
				dan:   jtx.NewAccount("dan"),
				ed:    jtx.NewAccount("ed"),
				xrp:   jtx.XRPTxAmountFromXRP,
			}
			f.usd = func(value float64) tx.Amount { return jtx.USD(f.gw, value) }
			f.eur = func(value float64) tx.Amount { return jtx.EUR(f.gw, value) }
			f.env.SetFeature("fixCleanup3_5_1", fix351)
			for _, account := range []*jtx.Account{f.gw, f.alice, f.bob, f.dan, f.ed} {
				f.env.FundAmount(account, uint64(jtx.XRP(10_000)))
			}
			f.env.Close()
			run(f, fix351)
		})
	}
}

func (f *persistentDeleteFixture) hold(account *jtx.Account, amounts ...tx.Amount) {
	f.t.Helper()
	for _, amount := range amounts {
		limit := tx.NewIssuedAmount(1000, 0, amount.Currency, amount.Issuer)
		f.env.Trust(account, limit)
		if !amount.IsZero() {
			f.pay(f.gw, account, amount)
		}
	}
	f.env.Close()
}

func (f *persistentDeleteFixture) pay(from, to *jtx.Account, amount tx.Amount) {
	f.t.Helper()
	jtx.RequireTxSuccess(f.t, f.env.Submit(payment.PayIssued(from, to, amount).Build()))
}

func (f *persistentDeleteFixture) place(offer *OfferCreateBuilder) keylet.Keylet {
	f.t.Helper()
	key := keylet.Offer(offer.account.ID, f.env.Seq(offer.account))
	jtx.RequireTxSuccess(f.t, f.env.Submit(offer.Build()))
	return key
}

func (f *persistentDeleteFixture) placeUnfunded(owner *jtx.Account) keylet.Keylet {
	f.t.Helper()
	f.hold(owner, f.eur(10))
	key := f.place(OfferCreate(owner, f.usd(10), f.eur(10)))
	f.pay(owner, f.gw, f.eur(10))
	f.env.Close()
	return key
}

func (f *persistentDeleteFixture) claimed(txn tx.Transaction, code string) jtx.TxResult {
	f.t.Helper()
	result := f.env.Submit(txn)
	jtx.RequireTxClaimed(f.t, result, code)
	f.env.Close()
	return result
}

func (f *persistentDeleteFixture) requireDeleted(result jtx.TxResult, keys ...keylet.Keylet) {
	f.t.Helper()
	jtx.RequireDeleted(f.t, f.env, result, keys...)
}

func (f *persistentDeleteFixture) requireKept(result jtx.TxResult, keys ...keylet.Keylet) {
	f.t.Helper()
	jtx.RequireNotDeleted(f.t, f.env, result, keys...)
}

func TestKilledOfferDeletesUnfundedOffersOnce(t *testing.T) {
	forEachCleanup351(t, func(f *persistentDeleteFixture, _ bool) {
		f.hold(f.alice, f.usd(100))
		bobOffer := f.placeUnfunded(f.bob)
		balance, sequence := f.env.Balance(f.alice), f.env.Seq(f.alice)

		killed := OfferCreate(f.alice, f.eur(10), f.usd(10)).FillOrKill().Build()
		retry := f.env.SubmitWithFlags(killed, tx.TapRETRY)
		jtx.RequireTxClaimed(f.t, retry, "tecKILLED")
		f.requireDeleted(retry, bobOffer)

		final := f.env.SubmitWithFlags(killed, tx.TapNONE)
		require.Equal(f.t, "tefPAST_SEQ", final.Code)
		require.False(f.t, final.Applied)
		require.Equal(f.t, sequence+1, f.env.Seq(f.alice))
		require.Equal(f.t, balance-retry.Fee, f.env.Balance(f.alice))
	})
}

func TestOfferWithoutReserveKeepsOnlyTheUnfundedRemoval(t *testing.T) {
	forEachCleanup351(t, func(f *persistentDeleteFixture, fix351 bool) {
		f.hold(f.alice, f.usd(100))
		target := Reserve(f.env, 2) + f.env.BaseFee() - 1
		jtx.RequireTxSuccess(f.t, f.env.Submit(
			payment.Pay(f.alice, f.gw, f.env.Balance(f.alice)-f.env.BaseFee()-target).Build()))
		f.env.Close()

		canceled := f.env.Seq(f.alice)
		aliceOffer := f.place(OfferCreate(f.alice, f.xrp(1), f.usd(1)))
		bobOffer := f.placeUnfunded(f.bob)

		result := f.claimed(
			OfferCreate(f.alice, f.eur(10), f.usd(10)).OfferSequence(canceled).Build(),
			"tecINSUF_RESERVE_OFFER")
		f.requireKept(result, aliceOffer)
		jtx.RequireDeletion(f.t, f.env, result, bobOffer, fix351)
	})
}

func TestKilledOfferDoesNotKeepItsOfferSequenceCancel(t *testing.T) {
	forEachCleanup351(t, func(f *persistentDeleteFixture, _ bool) {
		f.hold(f.alice, f.usd(100))
		canceled := f.env.Seq(f.alice)
		aliceOffer := f.place(OfferCreate(f.alice, f.xrp(1), f.usd(1)))
		bobOffer := f.placeUnfunded(f.bob)

		result := f.claimed(
			OfferCreate(f.alice, f.eur(10), f.usd(10)).OfferSequence(canceled).FillOrKill().Build(),
			"tecKILLED")
		f.requireDeleted(result, bobOffer)
		f.requireKept(result, aliceOffer)
	})
}

func TestSelfCrossedOfferSurvivesAnOfferWithoutReserve(t *testing.T) {
	forEachCleanup351(t, func(f *persistentDeleteFixture, _ bool) {
		f.hold(f.alice, f.usd(100), f.eur(100))
		aliceOffer := f.place(OfferCreate(f.alice, f.usd(10), f.eur(10)))
		f.env.Close()
		jtx.RequireOwnerCount(f.t, f.env, f.alice, 3)

		burn := 2*f.env.BaseFee() + 1
		target := Reserve(f.env, 3) - 1
		jtx.RequireTxSuccess(f.t, f.env.Submit(
			payment.Pay(f.alice, f.gw, f.env.Balance(f.alice)-f.env.BaseFee()-burn-target).Build()))
		f.env.NoopWithFee(f.alice, burn)
		f.env.Close()
		jtx.RequireBalance(f.t, f.env, f.alice, target)

		result := f.claimed(OfferCreate(f.alice, f.eur(10), f.usd(10)).Build(), "tecINSUF_RESERVE_OFFER")
		f.requireKept(result, aliceOffer)
	})
}

func TestSelfCrossedOfferSurvivesAKilledOffer(t *testing.T) {
	forEachCleanup351(t, func(f *persistentDeleteFixture, fix351 bool) {
		f.hold(f.alice, f.usd(100), f.eur(100))
		aliceOffer := f.place(OfferCreate(f.alice, f.usd(10), f.eur(10)))
		bobOffer := f.placeUnfunded(f.bob)

		result := f.claimed(OfferCreate(f.alice, f.eur(10), f.usd(10)).FillOrKill().Build(), "tecKILLED")
		jtx.RequireDeletion(f.t, f.env, result, aliceOffer, !fix351)
		f.requireDeleted(result, bobOffer)
	})
}

func TestKilledOfferKeepsOffersItsOwnFillsUnfunded(t *testing.T) {
	forEachCleanup351(t, func(f *persistentDeleteFixture, _ bool) {
		f.hold(f.alice, f.usd(100), f.eur(0))
		f.hold(f.bob, f.usd(0), f.eur(10))
		f.hold(f.ed, f.usd(0))

		directOffer := f.place(OfferCreate(f.bob, f.usd(9), f.eur(10)))
		bridgedOffer := f.place(OfferCreate(f.bob, f.xrp(10), f.eur(10)))
		f.place(OfferCreate(f.ed, f.usd(10), f.xrp(10)))
		f.env.Close()

		result := f.claimed(OfferCreate(f.alice, f.eur(20), f.usd(20)).FillOrKill().Build(), "tecKILLED")
		f.requireKept(result, directOffer, bridgedOffer)
	})
}

func TestKilledOfferDeletesTheTakersDeadOffer(t *testing.T) {
	for _, expired := range []bool{true, false} {
		t.Run(fmt.Sprintf("expired=%t", expired), func(t *testing.T) {
			forEachCleanup351(t, func(f *persistentDeleteFixture, _ bool) {
				f.hold(f.alice, f.usd(100), f.eur(10))
				f.hold(f.bob, f.usd(0), f.eur(10))

				dead := OfferCreate(f.alice, f.usd(1), f.eur(10))
				if expired {
					dead.Expiration(LastClose(f.env) + 1)
				}
				deadOffer := f.place(dead)
				f.place(OfferCreate(f.bob, f.usd(10), f.eur(10)))
				f.env.Close()
				f.env.Close()
				if !expired {
					f.pay(f.alice, f.gw, f.eur(10))
					f.env.Close()
				}

				result := f.claimed(OfferCreate(f.alice, f.eur(20), f.usd(20)).FillOrKill().Build(), "tecKILLED")
				f.requireDeleted(result, deadOffer)
			})
		})
	}
}

func TestKilledOfferDeletesAnExpiredOfferAfterAFundsChange(t *testing.T) {
	forEachCleanup351(t, func(f *persistentDeleteFixture, _ bool) {
		f.hold(f.alice, f.usd(100), f.eur(0))
		f.hold(f.bob, f.usd(0), f.eur(20))
		f.hold(f.ed, f.usd(0))

		directOffer := f.place(OfferCreate(f.bob, f.usd(9), f.eur(10)))
		bridgedOffer := f.place(OfferCreate(f.bob, f.xrp(10), f.eur(10)).Expiration(LastClose(f.env) + 1))
		f.place(OfferCreate(f.ed, f.usd(10), f.xrp(10)))
		f.env.Close()
		f.env.Close()

		result := f.claimed(OfferCreate(f.alice, f.eur(20), f.usd(20)).FillOrKill().Build(), "tecKILLED")
		f.requireKept(result, directOffer)
		f.requireDeleted(result, bridgedOffer)
	})
}

func TestPaymentBelowDeliverMinDeletesUnfundedOffers(t *testing.T) {
	forEachCleanup351(t, func(f *persistentDeleteFixture, fix351 bool) {
		carol, frank := jtx.NewAccount("carol"), jtx.NewAccount("frank")
		f.env.FundAmount(carol, uint64(jtx.XRP(10_000)))
		f.env.FundAmount(frank, uint64(jtx.XRP(10_000)))
		f.env.Close()
		f.hold(f.alice, f.usd(100))
		f.hold(f.bob, f.usd(0), f.eur(10))
		f.hold(carol, f.eur(0))
		f.hold(f.ed, f.usd(0))

		directOffer := f.place(OfferCreate(f.bob, f.usd(9), f.eur(10)))
		bridgedOffer := f.place(OfferCreate(f.bob, f.xrp(10), f.eur(10)))
		f.place(OfferCreate(f.ed, f.usd(10), f.xrp(10)))
		danOffer := f.placeUnfunded(f.dan)

		payEUR := func() *payment.PaymentBuilder {
			toEUR := paymenttx.PathStep{Currency: "EUR", Issuer: f.gw.Address}
			return payment.PayIssued(f.alice, carol, f.eur(20)).
				SendMax(f.usd(20)).
				Paths([][]paymenttx.PathStep{{toEUR}, {{Currency: "XRP"}, toEUR}})
		}
		belowDeliverMin := func() tx.Transaction {
			return payEUR().PartialPayment().DeliverMin(f.eur(15)).Build()
		}

		result := f.claimed(payEUR().Build(), "tecPATH_PARTIAL")
		f.requireKept(result, directOffer, bridgedOffer, danOffer)

		result = f.claimed(belowDeliverMin(), "tecPATH_PARTIAL")
		f.requireKept(result, directOffer, bridgedOffer)
		jtx.RequireDeletion(f.t, f.env, result, danOffer, fix351)

		f.hold(frank, f.eur(1))
		f.place(OfferCreate(frank, f.xrp(10), f.eur(1)))
		f.place(OfferCreate(f.ed, f.usd(10), f.xrp(10)))
		f.env.Close()

		result = f.claimed(belowDeliverMin(), "tecPATH_PARTIAL")
		f.requireKept(result, directOffer, bridgedOffer)
		jtx.RequireIOUBalance(f.t, f.env, carol, f.gw, "EUR", 0)
	})
}

func TestKilledOfferDeletesUpToTheReplayLimit(t *testing.T) {
	const (
		replayLimit = 512
		offerCount  = replayLimit + 88
	)
	forEachCleanup351(t, func(f *persistentDeleteFixture, fix351 bool) {
		f.env.FundAmount(f.bob, uint64(jtx.XRP(100_000)))
		f.env.Close()
		f.hold(f.alice, f.usd(100))
		f.hold(f.bob, f.eur(10))
		for i := range offerCount {
			f.place(OfferCreate(f.bob, f.usd(10), f.eur(10)))
			if i%100 == 99 {
				f.env.Close()
			}
		}
		f.pay(f.bob, f.gw, f.eur(10))
		f.env.Close()
		jtx.RequireOwnerCount(f.t, f.env, f.bob, offerCount+1)

		f.claimed(OfferCreate(f.alice, f.eur(10), f.usd(10)).FillOrKill().Build(), "tecKILLED")

		remaining := uint32(0)
		if fix351 {
			remaining = offerCount - replayLimit
		}
		jtx.RequireOwnerCount(f.t, f.env, f.bob, remaining+1)
		RequireOfferCount(f.t, f.env, f.bob, remaining)
	})
}

package mpt_test

import (
	"fmt"
	"testing"

	jtx "github.com/LeJamon/go-xrpl/internal/testing"
	"github.com/LeJamon/go-xrpl/internal/testing/mpt"
	offertest "github.com/LeJamon/go-xrpl/internal/testing/offer"
	"github.com/LeJamon/go-xrpl/internal/testing/payment"
	"github.com/LeJamon/go-xrpl/keylet"
)

func TestKilledOfferAndTheIssuersMPTCapacity(t *testing.T) {
	const capacity = 10
	setup := func(t *testing.T, fix351 bool, holder *jtx.Account) (*jtx.TestEnv, *jtx.Account, *mpt.MPTTester) {
		t.Helper()
		env := jtx.NewTestEnv(t)
		env.EnableFeature("MPTokensV2")
		env.SetFeature("fixCleanup3_5_1", fix351)
		issuer := jtx.NewAccount("issuer")
		token := mpt.NewMPTTester(t, env, issuer, mpt.MPTInit{Holders: []*jtx.Account{holder}})
		env.Close()
		maximum := uint64(capacity)
		token.Create(mpt.CreateOpts{MaxAmt: &maximum, Flags: mpt.TfMPTCanTrade | mpt.TfMPTCanTransfer})
		token.Authorize(mpt.AuthorizeOpts{Account: holder})
		env.Close()
		return env, issuer, token
	}
	place := func(t *testing.T, env *jtx.TestEnv, owner *jtx.Account, offer *offertest.OfferCreateBuilder) keylet.Keylet {
		t.Helper()
		key := keylet.Offer(owner.ID, env.Seq(owner))
		jtx.RequireTxSuccess(t, env.Submit(offer.Build()))
		return key
	}

	for _, fix351 := range []bool{false, true} {
		t.Run(fmt.Sprintf("offer unfunded by the transaction stays, fixCleanup3_5_1=%t", fix351), func(t *testing.T) {
			buyer, ed := jtx.NewAccount("buyer"), jtx.NewAccount("ed")
			env, issuer, token := setup(t, fix351, buyer)
			env.Fund(ed)
			env.Close()
			env.Trust(buyer, jtx.USD(issuer, 100))
			env.Trust(ed, jtx.USD(issuer, 100))
			jtx.RequireTxSuccess(t, env.Submit(payment.PayIssued(issuer, buyer, jtx.USD(issuer, 100)).Build()))
			env.Close()

			direct := place(t, env, issuer, offertest.OfferCreate(issuer, jtx.USD(issuer, 9), token.MPTAmount(capacity)))
			bridged := place(t, env, issuer, offertest.OfferCreate(issuer, jtx.XRPTxAmountFromXRP(10), token.MPTAmount(capacity)))
			place(t, env, ed, offertest.OfferCreate(ed, jtx.USD(issuer, 10), jtx.XRPTxAmountFromXRP(10)))
			env.Close()

			result := env.Submit(offertest.OfferCreate(buyer, token.MPTAmount(2*capacity), jtx.USD(issuer, 20)).FillOrKill().Build())
			jtx.RequireTxClaimed(t, result, "tecKILLED")
			env.Close()
			jtx.RequireNotDeleted(t, env, result, direct, bridged)
		})

		t.Run(fmt.Sprintf("offer without capacity is deleted, fixCleanup3_5_1=%t", fix351), func(t *testing.T) {
			holder := jtx.NewAccount("holder")
			env, issuer, token := setup(t, fix351, holder)
			dead := place(t, env, issuer, offertest.OfferCreate(issuer, jtx.XRPTxAmountFromXRP(10), token.MPTAmount(capacity)))
			token.Pay(issuer, holder, capacity)
			env.Close()

			result := env.Submit(offertest.OfferCreate(issuer, token.MPTAmount(capacity), jtx.XRPTxAmountFromXRP(10)).FillOrKill().Build())
			jtx.RequireTxClaimed(t, result, "tecKILLED")
			env.Close()
			jtx.RequireDeleted(t, env, result, dead)
		})
	}
}

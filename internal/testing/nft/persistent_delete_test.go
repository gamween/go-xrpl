package nft_test

import (
	"encoding/hex"
	"fmt"
	"testing"
	"time"

	jtx "github.com/LeJamon/go-xrpl/internal/testing"
	"github.com/LeJamon/go-xrpl/internal/testing/nft"
	"github.com/LeJamon/go-xrpl/internal/tx"
	"github.com/LeJamon/go-xrpl/internal/tx/nftoken"
	"github.com/LeJamon/go-xrpl/keylet"
)

func TestBrokeredSaleDeletesBothExpiredOffers(t *testing.T) {
	for _, fix351 := range []bool{false, true} {
		t.Run(fmt.Sprintf("fixCleanup3_5_1=%t", fix351), func(t *testing.T) {
			env := jtx.NewTestEnv(t)
			env.SetFeature("fixCleanup3_5_1", fix351)
			seller, buyer, broker := jtx.NewAccount("seller"), jtx.NewAccount("buyer"), jtx.NewAccount("broker")
			env.Fund(seller, buyer, broker)
			env.Close()

			tokenID := nft.GetNextNFTokenID(env, seller, 0, nftoken.NFTokenFlagTransferable, 0)
			jtx.RequireTxSuccess(t, env.Submit(nft.NFTokenMint(seller, 0).Transferable().Build()))
			env.Close()

			price, expiration := tx.NewXRPAmount(1_000_000), env.NowRipple()+100
			sell := keylet.NFTokenOffer(seller.ID, env.Seq(seller))
			jtx.RequireTxSuccess(t, env.Submit(nft.NFTokenCreateSellOffer(seller, tokenID, price).Expiration(expiration).Build()))
			buy := keylet.NFTokenOffer(buyer.ID, env.Seq(buyer))
			jtx.RequireTxSuccess(t, env.Submit(nft.NFTokenCreateBuyOffer(buyer, tokenID, price, seller).Expiration(expiration).Build()))
			env.AdvanceTime(300 * time.Second)
			env.Close()

			result := env.Submit(nft.NFTokenBrokeredSale(broker, hex.EncodeToString(sell.Key[:]), hex.EncodeToString(buy.Key[:])).Build())
			jtx.RequireTxClaimed(t, result, jtx.TecEXPIRED)
			env.Close()
			jtx.RequireDeleted(t, env, result, sell, buy)
			jtx.RequireOwnerCount(t, env, seller, 1)
			jtx.RequireOwnerCount(t, env, buyer, 0)
		})
	}
}

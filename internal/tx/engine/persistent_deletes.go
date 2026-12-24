package engine

import (
	"github.com/LeJamon/go-xrpl/internal/ledger/state"
	txcore "github.com/LeJamon/go-xrpl/internal/tx"
	"github.com/LeJamon/go-xrpl/internal/tx/applystate"
	"github.com/LeJamon/go-xrpl/internal/tx/credential"
	"github.com/LeJamon/go-xrpl/internal/tx/ter"
	"github.com/LeJamon/go-xrpl/keylet"
	"github.com/LeJamon/go-xrpl/ledger/entry"
)

// maxPersistentDeletes limits a replay, all entry types together.
const maxPersistentDeletes = 512

// replayPersistentDeletes erases again, through the recovery table, the entries
// that the discarded transaction recorded as persistent deletes.
func (e *Engine) replayPersistentDeletes(st *applyState, tecTable *applystate.ApplyStateTable, account *state.AccountRoot, result ter.Result) ter.Result {
	erased := 0
	for _, key := range st.table.PersistentKeys() {
		if erased == maxPersistentDeletes {
			break
		}
		data, err := tecTable.Read(keylet.Keylet{Key: key})
		if err != nil {
			return ter.TefINTERNAL
		}
		if data == nil {
			continue
		}
		entryType, err := state.DecodeType(data)
		if err != nil {
			return ter.TefINTERNAL
		}
		// AMMWithdraw and AMMClawback record lines too, and may fail after a balance change.
		if entryType == entry.TypeRippleState && result != ter.TecINCOMPLETE {
			continue
		}
		erased++

		if r := e.replayPersistentDelete(st, tecTable, account, entryType, key); r != ter.TesSUCCESS {
			return r
		}
	}
	return ter.TesSUCCESS
}

func (e *Engine) replayPersistentDelete(st *applyState, tecTable *applystate.ApplyStateTable, account *state.AccountRoot, entryType entry.Type, key [32]byte) ter.Result {
	keys := [][32]byte{key}
	switch entryType {
	case entry.TypeOffer:
		return e.removeUnfundedOffers(tecTable, keys)
	case entry.TypeNFTokenOffer:
		deleteNFTokenOfferOnView(tecTable, keylet.Keylet{Key: key})
	case entry.TypeCredential:
		e.removeExpiredCredentials(st, tecTable, account, keys)
	case entry.TypeRippleState:
		e.removeDeletedTrustLines(tecTable, keys)
	default:
		return ter.TefINTERNAL
	}
	return ter.TesSUCCESS
}

// removeExpiredCredentials re-deletes the supplied credential keys through the
// recovery table.
func (e *Engine) removeExpiredCredentials(st *applyState, tecTable *applystate.ApplyStateTable, account *state.AccountRoot, keys [][32]byte) {
	tecCtx := &txcore.ApplyContext{
		View:             tecTable,
		Account:          account,
		AccountID:        st.accountID,
		Common:           st.common,
		SourceFeeCharged: st.sourceFeeCharged(),
		Config:           e.config,
		TxHash:           st.txHash,
		Metadata:         st.metadata,
		InnerInvariants:  e,
		Log:              e.logger,
		Ctx:              st.ctx,
	}
	for _, credentialKey := range keys {
		credentialKL := keylet.Keylet{Key: credentialKey}
		credentialData, err := tecTable.Read(credentialKL)
		if err != nil || credentialData == nil {
			continue
		}
		credentialEntry, err := credential.ParseCredentialEntry(credentialData)
		if err != nil {
			continue
		}
		if result := credential.DeleteSLE(tecCtx, credentialKL, credentialEntry); result != ter.TesSUCCESS {
			e.logger.Error("failed to re-delete expired credential", "result", result)
		}
	}
}

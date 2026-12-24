package tx

// persistentDeleteView carries its persistent deletes to the view it is applied to.
type persistentDeleteView interface {
	MarkPersistent(key [32]byte)
}

// MarkPersistent records that the entry erased from view must stay erased after a tec.
func MarkPersistent(view LedgerView, key [32]byte) {
	if v, ok := view.(persistentDeleteView); ok {
		v.MarkPersistent(key)
	}
}

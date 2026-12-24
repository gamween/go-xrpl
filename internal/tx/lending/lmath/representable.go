package lmath

import "strings"

// ComputeIfRepresentable reports false, with fixLendingProtocolV1_2, when compute panics on a value too large for its asset.
func ComputeIfRepresentable[T any](rules Rules, compute func() T) (result T, ok bool) {
	if rules.FixLendingProtocolV1_2 {
		defer func() {
			if recovered := recover(); recovered != nil {
				if !isOutOfRangePanic(recovered) {
					panic(recovered)
				}
				ok = false
			}
		}()
	}
	return compute(), true
}

func isOutOfRangePanic(recovered any) bool {
	message, _ := recovered.(string)
	return strings.HasPrefix(message, "XRPLNumber") ||
		message == "IOUAmount overflow" || message == "Native currency amount out of range"
}

package lmath

import (
	"github.com/LeJamon/go-xrpl/internal/ledger/state"
	"github.com/LeJamon/go-xrpl/internal/tx/ter"
)

// minN / maxN / clampN are the Number analogues of std::min/max/clamp.
func minN(a, b N) N {
	if a.Cmp(b) <= 0 {
		return a
	}
	return b
}

func maxN(a, b N) N {
	if a.Cmp(b) >= 0 {
		return a
	}
	return b
}

func clampN(v, lo, hi N) N { return maxN(lo, minN(v, hi)) }

func isNeg(n N) bool  { return n.Signum() < 0 }
func gtZero(n N) bool { return n.Signum() > 0 }

// PaymentSpecialCase distinguishes a regular payment from the loan-closing final
// payment and from an extra (overpayment) beyond the schedule.
type PaymentSpecialCase int

const (
	SpecialNone PaymentSpecialCase = iota
	SpecialFinal
	SpecialExtra
)

// LoanPaymentType selects the payment path. regular/late/full are mutually
// exclusive; overpayment follows the regular path with extra work at the end.
type LoanPaymentType int

const (
	PaymentRegular LoanPaymentType = iota
	PaymentLate
	PaymentFull
	PaymentOverpayment
)

// LoanState captures the outstanding parts of a loan. interestOutstanding =
// interestDue + managementFeeDue = valueOutstanding - principalOutstanding.
type LoanState struct {
	ValueOutstanding     N
	PrincipalOutstanding N
	InterestDue          N
	ManagementFeeDue     N
}

// InterestOutstanding is the total interest (net interest plus management fee).
func (s LoanState) InterestOutstanding() N { return s.InterestDue.Add(s.ManagementFeeDue) }

// LoanProperties are the derived amortization properties of a loan.
type LoanProperties struct {
	PeriodicPayment       N
	LoanState             LoanState
	LoanScale             int
	FirstPaymentPrincipal N
}

// LoanStateDeltas is the per-component difference between two LoanStates.
type LoanStateDeltas struct {
	Principal     N
	Interest      N
	ManagementFee N
}

// Total sums the three deltas.
func (d LoanStateDeltas) Total() N { return d.Principal.Add(d.Interest).Add(d.ManagementFee) }

// nonNegative floors each delta at zero.
func (d *LoanStateDeltas) nonNegative() {
	if isNeg(d.Principal) {
		d.Principal = zeroLike(d.Principal)
	}
	if isNeg(d.Interest) {
		d.Interest = zeroLike(d.Interest)
	}
	if isNeg(d.ManagementFee) {
		d.ManagementFee = zeroLike(d.ManagementFee)
	}
}

// PaymentComponents are the tracked "delta" values a single payment removes from
// the loan object.
type PaymentComponents struct {
	TrackedValueDelta         N
	TrackedPrincipalDelta     N
	TrackedManagementFeeDelta N
	SpecialCase               PaymentSpecialCase
}

// TrackedInterestPart derives the tracked interest paid to the vault.
func (p PaymentComponents) TrackedInterestPart() N {
	return p.TrackedValueDelta.Sub(p.TrackedPrincipalDelta.Add(p.TrackedManagementFeeDelta))
}

// ExtendedPaymentComponents adds untracked fee/interest (paid directly, not part
// of the amortization schedule) and the total amount due from the borrower.
type ExtendedPaymentComponents struct {
	PaymentComponents
	UntrackedManagementFee N
	UntrackedInterest      N
	TotalDue               N
}

func newExtended(p PaymentComponents, fee, interest N) ExtendedPaymentComponents {
	return ExtendedPaymentComponents{
		PaymentComponents:      p,
		UntrackedManagementFee: fee,
		UntrackedInterest:      interest,
		TotalDue:               p.TrackedValueDelta.Add(interest).Add(fee),
	}
}

// LoanPaymentParts is the breakdown of a processed payment.
type LoanPaymentParts struct {
	PrincipalPaid N
	InterestPaid  N
	ValueChange   N
	FeePaid       N
}

func (p *LoanPaymentParts) add(o LoanPaymentParts) {
	p.PrincipalPaid = p.PrincipalPaid.Add(o.PrincipalPaid)
	p.InterestPaid = p.InterestPaid.Add(o.InterestPaid)
	p.ValueChange = p.ValueChange.Add(o.ValueChange)
	p.FeePaid = p.FeePaid.Add(o.FeePaid)
}

func newParts(reference N) LoanPaymentParts {
	zero := zeroLike(reference)
	return LoanPaymentParts{PrincipalPaid: zero, InterestPaid: zero, ValueChange: zero, FeePaid: zero}
}

// subStates returns the per-component delta lhs - rhs (rippled operator-).
func subStates(lhs, rhs LoanState) LoanStateDeltas {
	return LoanStateDeltas{
		Principal:     lhs.PrincipalOutstanding.Sub(rhs.PrincipalOutstanding),
		Interest:      lhs.InterestDue.Sub(rhs.InterestDue),
		ManagementFee: lhs.ManagementFeeDue.Sub(rhs.ManagementFeeDue),
	}
}

// addStateDeltas returns lhs + rhs.
func addStateDeltas(lhs LoanState, rhs LoanStateDeltas) LoanState {
	return LoanState{
		ValueOutstanding:     lhs.ValueOutstanding.Add(rhs.Total()),
		PrincipalOutstanding: lhs.PrincipalOutstanding.Add(rhs.Principal),
		InterestDue:          lhs.InterestDue.Add(rhs.Interest),
		ManagementFeeDue:     lhs.ManagementFeeDue.Add(rhs.ManagementFee),
	}
}

// ConstructLoanState builds a LoanState from the three tracked loan values,
// deriving interestDue (rippled constructLoanState).
func ConstructLoanState(totalValue, principal, managementFee N) LoanState {
	return LoanState{
		ValueOutstanding:     totalValue,
		PrincipalOutstanding: principal,
		InterestDue:          totalValue.Sub(principal).Sub(managementFee),
		ManagementFeeDue:     managementFee,
	}
}

// computeTheoreticalLoanState computes the full-precision loan state for a point
// in the amortization schedule (rippled computeTheoreticalLoanState, eqs. 30-33).
func computeTheoreticalLoanState(rules Rules, periodicPayment, periodicRate N, paymentRemaining uint32, managementFeeRate uint32) LoanState {
	if paymentRemaining == 0 {
		zero := zeroLike(periodicPayment)
		return LoanState{zero, zero, zero, zero}
	}
	totalValueOutstanding := periodicPayment.Mul(numULike(periodicPayment, paymentRemaining))
	principalOutstanding := loanPrincipalFromPeriodicPayment(rules, periodicPayment, periodicRate, paymentRemaining)
	interestGross := totalValueOutstanding.Sub(principalOutstanding)
	managementFee := tenthBipsOfValue(interestGross, managementFeeRate)
	interestNet := interestGross.Sub(managementFee)
	return LoanState{
		ValueOutstanding:     totalValueOutstanding,
		PrincipalOutstanding: principalOutstanding,
		InterestDue:          interestNet,
		ManagementFeeDue:     managementFee,
	}
}

// scheduledValueRounding rounds up only a loan that charges interest.
func scheduledValueRounding(periodicRate N) state.RoundingMode {
	if periodicRate.IsZero() {
		return state.RoundToNearest
	}
	return state.RoundUpward
}

// scheduledValue is what paymentsRemaining periodic payments are worth at scale.
func scheduledValue(asset Asset, periodicPayment, periodicRate N, paymentsRemaining uint32, scale int) N {
	mode := scheduledValueRounding(periodicRate)
	return roundToAsset(asset, periodicPayment.MulRounded(numULike(periodicPayment, paymentsRemaining), mode), scale, mode)
}

// ComputeLoanPropertiesRate derives a loan's properties from the periodic rate
// (rippled computeLoanProperties, the Number-rate overload).
func ComputeLoanPropertiesRate(rules Rules, asset Asset, principalOutstanding N, periodicRate N, paymentsRemaining uint32, managementFeeRate uint32, minimumScale int) LoanProperties {
	periodicPayment := loanPeriodicPayment(rules, principalOutstanding, periodicRate, paymentsRemaining)

	// The scale is derived from the rounded total value.
	guardMode := scheduledValueRounding(periodicRate)
	unrounded := principalOutstanding
	if !rules.FixLendingProtocolV1_2 || !periodicRate.IsZero() {
		unrounded = periodicPayment.MulRounded(numULike(periodicPayment, paymentsRemaining), guardMode)
	}
	loanScale := minimumScale
	if e := unrounded.AssetExponent(asset.Integral, guardMode); e > loanScale {
		loanScale = e
	}
	totalValueOutstanding := roundToAsset(asset, unrounded, loanScale, guardMode)

	roundedPrincipal := roundToAssetNearest(asset, principalOutstanding, loanScale)
	totalInterest := totalValueOutstanding.Sub(roundedPrincipal)
	feeOwed := computeManagementFee(rules, asset, totalInterest, managementFeeRate, loanScale)

	startingState := computeTheoreticalLoanState(rules, periodicPayment, periodicRate, paymentsRemaining, managementFeeRate)
	zero := zeroLike(principalOutstanding)
	firstPaymentState := LoanState{zero, zero, zero, zero}
	if paymentsRemaining >= 1 {
		firstPaymentState = computeTheoreticalLoanState(rules, periodicPayment, periodicRate, paymentsRemaining-1, managementFeeRate)
	}
	firstPaymentPrincipal := startingState.PrincipalOutstanding.Sub(firstPaymentState.PrincipalOutstanding)

	return LoanProperties{
		PeriodicPayment:       periodicPayment,
		LoanState:             ConstructLoanState(totalValueOutstanding, roundedPrincipal, feeOwed),
		LoanScale:             loanScale,
		FirstPaymentPrincipal: firstPaymentPrincipal,
	}
}

// ComputeLoanProperties derives a loan's properties from the annualized interest
// rate and payment interval (rippled computeLoanProperties, the rate overload).
func ComputeLoanProperties(rules Rules, asset Asset, principalOutstanding N, interestRate uint32, paymentInterval uint32, paymentsRemaining uint32, managementFeeRate uint32, minimumScale int) LoanProperties {
	periodicRate := loanPeriodicRateLike(principalOutstanding, interestRate, paymentInterval, state.RoundToNearest)
	return ComputeLoanPropertiesRate(rules, asset, principalOutstanding, periodicRate, paymentsRemaining, managementFeeRate, minimumScale)
}

// CheckLoanGuards validates that a loan can be amortized as specified (rippled
// checkLoanGuards). Returns tesSUCCESS or the failing tec.
func CheckLoanGuards(asset Asset, principalRequested N, expectInterest bool, paymentTotal uint32, properties LoanProperties) ter.Result {
	totalInterestOutstanding := properties.LoanState.ValueOutstanding.Sub(principalRequested)
	if expectInterest && totalInterestOutstanding.Signum() <= 0 {
		return ter.TecPRECISION_LOSS
	}
	if !expectInterest && totalInterestOutstanding.Signum() > 0 {
		return ter.TecINTERNAL
	}
	if properties.FirstPaymentPrincipal.Signum() <= 0 {
		return ter.TecPRECISION_LOSS
	}
	roundedPayment := roundPeriodicPayment(asset, properties.PeriodicPayment, properties.LoanScale)
	if roundedPayment.IsZero() {
		return ter.TecPRECISION_LOSS
	}
	// Guard 4: the loan must amortize in exactly paymentTotal payments.
	computedPayments := properties.LoanState.ValueOutstanding.DivRounded(roundedPayment, state.RoundUpward).ToInt64WithMode(state.RoundUpward)
	if computedPayments != int64(paymentTotal) {
		return ter.TecPRECISION_LOSS
	}
	return ter.TesSUCCESS
}

// FixedFees are the fees a LoanSet adds to the payments of its loan.
type FixedFees struct {
	Service, Late, Close N
	CloseInterestRate    uint32
}

// FixedFeesFit reports whether the fixed fees keep the largest late and full payments exact at the loan scale.
func FixedFeesFit(asset Asset, principalRequested N, paymentTotal uint32, properties LoanProperties, fees FixedFees) bool {
	const up = state.RoundUpward
	fits := func(total N) bool { return fitsAtLoanScale(asset, total, properties.LoanScale) }

	if !fees.Service.IsZero() || !fees.Late.IsZero() {
		largestInstalment := roundPeriodicPayment(asset, properties.PeriodicPayment, properties.LoanScale)
		if paymentTotal != 1 {
			// The last of several instalments can be one unit larger.
			largestInstalment = largestInstalment.AddRounded(numLike(largestInstalment, 1, properties.LoanScale), up)
		}
		if !fits(largestInstalment.AddRounded(fees.Service, up).AddRounded(fees.Late, up)) {
			return false
		}
	}
	// A single instalment cannot be paid in full, so its close fee is never charged.
	if fees.Close.IsZero() || paymentTotal == 1 {
		return true
	}
	closeInterest := TenthBipsOfValueRounded(principalRequested, fees.CloseInterestRate, up)
	return fits(principalRequested.AddRounded(closeInterest, up).AddRounded(fees.Close, up))
}

// computeOverpaymentComponents computes the payment components for an overpayment
// (rippled computeOverpaymentComponents, eqs. 20-22).
func computeOverpaymentComponents(rules Rules, asset Asset, loanScale int, overpayment N, overpaymentInterestRate, overpaymentFeeRate, managementFeeRate uint32) ExtendedPaymentComponents {
	charge := func(rate uint32) N {
		exact := TenthBipsOfValueRounded(overpayment, rate, rules.stepRounding())
		return roundToAsset(asset, exact, loanScale, rules.chargeRounding(state.RoundToNearest))
	}
	overpaymentFee, interest := charge(overpaymentFeeRate), charge(overpaymentInterestRate)
	roundedInterest, roundedManagementFee := computeInterestAndFeeParts(rules, asset, interest, managementFeeRate, loanScale)
	p := PaymentComponents{
		TrackedValueDelta:         overpayment.Sub(overpaymentFee),
		TrackedPrincipalDelta:     overpayment.Sub(roundedInterest).Sub(roundedManagementFee).Sub(overpaymentFee),
		TrackedManagementFeeDelta: roundedManagementFee,
		SpecialCase:               SpecialExtra,
	}
	return newExtended(p, overpaymentFee, roundedInterest)
}

// computeScheduledPaymentComponents splits a regular payment so that the value left follows the schedule.
func computeScheduledPaymentComponents(rules Rules, asset Asset, scale int, current LoanState, periodicPayment, roundedPeriodicPayment, periodicRate N, paymentRemaining uint32, managementFeeRate uint32) PaymentComponents {
	zero := zeroLike(current.ValueOutstanding)
	valueAfter := scheduledValue(asset, periodicPayment, periodicRate, paymentRemaining-1, scale)
	value := minN(current.ValueOutstanding.Sub(valueAfter), roundedPeriodicPayment)
	if !gtZero(value) {
		value = minN(roundedPeriodicPayment, current.ValueOutstanding)
	}
	valueLeft := current.ValueOutstanding.Sub(value)

	target := computeTheoreticalLoanState(rules, periodicPayment, periodicRate, paymentRemaining-1, managementFeeRate)
	targetPrincipal := roundToAsset(asset, target.PrincipalOutstanding, scale, state.RoundUpward)
	// A fee rounded up to all the value left would leave no principal for the last payment.
	targetFee := roundToAsset(asset, target.ManagementFeeDue, scale, state.RoundUpward)
	if targetFee.Cmp(valueLeft) >= 0 {
		targetFee = roundToAsset(asset, target.ManagementFeeDue, scale, state.RoundDownward)
	}
	scheduledFee := clampN(current.ManagementFeeDue.Sub(targetFee), zero, minN(current.ManagementFeeDue, value))

	// The floor keeps the interest left from going negative.
	principalFloor := current.PrincipalOutstanding.Add(current.ManagementFeeDue.Sub(scheduledFee)).Sub(valueLeft)
	principal := clampN(maxN(principalFloor, current.PrincipalOutstanding.Sub(targetPrincipal)), zero, current.PrincipalOutstanding)
	fee := minN(scheduledFee, maxN(zero, value.Sub(principal)))

	return PaymentComponents{
		TrackedValueDelta:         value,
		TrackedPrincipalDelta:     minN(principal, value.Sub(fee)),
		TrackedManagementFeeDelta: fee,
	}
}

// computePaymentComponents splits a scheduled periodic payment into principal,
// interest, and management-fee components, correcting accumulated rounding
// (rippled computePaymentComponents).
func computePaymentComponents(rules Rules, asset Asset, scale int, totalValueOutstanding, principalOutstanding, managementFeeOutstanding, periodicPayment, periodicRate N, paymentRemaining uint32, managementFeeRate uint32) PaymentComponents {
	roundedPeriodicPayment := roundPeriodicPayment(asset, periodicPayment, scale)

	if paymentRemaining == 1 || totalValueOutstanding.Cmp(roundedPeriodicPayment) <= 0 {
		return PaymentComponents{
			TrackedValueDelta:         totalValueOutstanding,
			TrackedPrincipalDelta:     principalOutstanding,
			TrackedManagementFeeDelta: managementFeeOutstanding,
			SpecialCase:               SpecialFinal,
		}
	}

	if rules.FixLendingProtocolV1_2 {
		current := ConstructLoanState(totalValueOutstanding, principalOutstanding, managementFeeOutstanding)
		return computeScheduledPaymentComponents(rules, asset, scale, current, periodicPayment, roundedPeriodicPayment, periodicRate, paymentRemaining, managementFeeRate)
	}

	trueTarget := computeTheoreticalLoanState(rules, periodicPayment, periodicRate, paymentRemaining-1, managementFeeRate)
	// Post-fixCleanup3_2_0: round principal up and interest down so that at a
	// coarse scale principal sticks at its floor (until the final payment clears
	// it) while interest absorbs each payment. Pre-amendment both round to nearest.
	principalMode, interestMode := state.RoundToNearest, state.RoundToNearest
	if rules.FixCleanup3_2_0 {
		principalMode, interestMode = state.RoundUpward, state.RoundDownward
	}
	roundedTarget := LoanState{
		ValueOutstanding:     roundToAssetNearest(asset, trueTarget.ValueOutstanding, scale),
		PrincipalOutstanding: roundToAsset(asset, trueTarget.PrincipalOutstanding, scale, principalMode),
		InterestDue:          roundToAsset(asset, trueTarget.InterestDue, scale, interestMode),
		ManagementFeeDue:     roundToAssetNearest(asset, trueTarget.ManagementFeeDue, scale),
	}

	currentLedgerState := ConstructLoanState(totalValueOutstanding, principalOutstanding, managementFeeOutstanding)
	deltas := subStates(currentLedgerState, roundedTarget)
	deltas.nonNegative()

	deltas.Principal = minN(deltas.Principal, currentLedgerState.PrincipalOutstanding)
	deltas.Interest = minN(minN(deltas.Interest, maxN(zeroLike(roundedPeriodicPayment), roundedPeriodicPayment.Sub(deltas.Principal))), currentLedgerState.InterestDue)
	deltas.ManagementFee = minN(minN(deltas.ManagementFee, roundedPeriodicPayment.Sub(deltas.Principal.Add(deltas.Interest))), currentLedgerState.ManagementFeeDue)

	takeFrom := func(component, excess *N) {
		if gtZero(*excess) {
			part := minN(*component, *excess)
			*component = component.Sub(part)
			*excess = excess.Sub(part)
		}
	}
	addressExcess := func(d *LoanStateDeltas, excess *N) {
		takeFrom(&d.Interest, excess)
		takeFrom(&d.ManagementFee, excess)
		takeFrom(&d.Principal, excess)
	}

	totalOverpayment := deltas.Total().Sub(currentLedgerState.ValueOutstanding)
	if gtZero(totalOverpayment) {
		addressExcess(&deltas, &totalOverpayment)
	}

	shortage := roundedPeriodicPayment.Sub(deltas.Total())
	if isNeg(shortage) {
		excess := shortage.Negate()
		addressExcess(&deltas, &excess)
	}

	return PaymentComponents{
		TrackedValueDelta:         clampN(deltas.Total(), zeroLike(currentLedgerState.ValueOutstanding), currentLedgerState.ValueOutstanding),
		TrackedPrincipalDelta:     clampN(deltas.Principal, zeroLike(currentLedgerState.PrincipalOutstanding), currentLedgerState.PrincipalOutstanding),
		TrackedManagementFeeDelta: clampN(deltas.ManagementFee, zeroLike(currentLedgerState.ManagementFeeDue), currentLedgerState.ManagementFeeDue),
	}
}

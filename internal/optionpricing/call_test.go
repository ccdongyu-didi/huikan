package optionpricing

import (
	"math"
	"testing"
)

func TestCallTreeAgreesWithNoDividendEuropeanReference(t *testing.T) {
	call := Call{Strike: 100, Years: 1, Rate: .05}
	const reference = 10.45058357
	price := call.Price(100, .2)
	if math.Abs(price-reference) > .07 {
		t.Fatalf("call price %.6f differs from Black-Scholes reference %.6f", price, reference)
	}
	call.American = true
	if american := call.Price(100, .2); math.Abs(american-price) > 1e-8 {
		t.Fatalf("non-dividend American call %.6f differs from European price %.6f", american, price)
	}
}

func TestCallImpliedVolatilityAndExerciseBoundaries(t *testing.T) {
	call := Call{Strike: 100, Years: .4, Rate: .04, DividendYield: .02, American: true}
	mark := call.Price(99, .31)
	iv, err := call.ImpliedVolatility(99, mark)
	if err != nil || math.Abs(iv-.31) > 1e-6 {
		t.Fatalf("implied volatility did not recover the scenario input: %.6f, %v", iv, err)
	}
	if _, err := call.ImpliedVolatility(125, 20); err == nil {
		t.Fatal("accepted a call mark below its intrinsic value")
	}
	call.DividendYield = .15
	american := call.Price(180, .18)
	call.American = false
	if european := call.Price(180, .18); !(american >= 80 && american > european) {
		t.Fatalf("early exercise comparison did not hold: %g, %g", american, european)
	}
	call.Years = 0
	if call.Price(105, .2) != 5 || call.Price(95, .2) != 0 {
		t.Fatal("expiry payoff is incorrect")
	}
}

func TestCallValuationApproximatesTheoreticalDeltaAndOneDayTheta(t *testing.T) {
	call := Call{Strike: 100, Years: 1, Rate: .05}
	value := call.Valuation(100, .20)
	if math.Abs(value.Delta-.63683065) > .02 {
		t.Fatalf("delta differs from the European reference: %+v", value)
	}
	if math.Abs(value.Theta-(-.01758)) > .004 {
		t.Fatalf("theta differs from the one-day European price change: %+v", value)
	}
	below, above := call.Valuation(85, .20), call.Valuation(115, .20)
	if below.Delta >= value.Delta || value.Delta >= above.Delta {
		t.Fatalf("call delta did not rise with spot: %+v %+v %+v", below, value, above)
	}
	call.Years = 1.0 / 365
	nearestExpiry := call.Valuation(100, .20)
	if nearestExpiry.Theta != -nearestExpiry.Price {
		t.Fatalf("one-day theta must reprice at intrinsic value on expiry: %+v", nearestExpiry)
	}
}

func TestPutPricingAndCalibration(t *testing.T) {
	put := Option{Strike: 100, Years: 1, Rate: .05, Put: true}
	// Black-Scholes European put, S=K=100, sigma=20%, T=1.
	if got := put.Price(100, .2); math.Abs(got-5.573526) > .04 {
		t.Fatal(got)
	}
	put.American = true
	mark := put.Price(100, .2)
	if math.Abs(mark-6.09) > .05 || put.Price(30, .1) < 70 {
		t.Fatal(mark)
	}
	iv, err := put.ImpliedVolatility(100, mark)
	if err != nil || math.Abs(iv-.2) > 1e-6 {
		t.Fatal(iv, err)
	}
	if _, err := put.ImpliedVolatility(30, 60); err == nil {
		t.Fatal("below exercise value")
	}
	put.Years = 0
	if put.Price(90, .2) != 10 {
		t.Fatal("expiry payoff")
	}
}

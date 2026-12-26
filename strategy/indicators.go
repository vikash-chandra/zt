package strategy

import (
	"math"

	"zerodha-trading/data"

	"go.uber.org/zap"
)

// Indicators calculates technical indicators
type Indicators struct {
	logger     *zap.Logger
	vwapWindow int
	atrPeriod  int
	obiWindow  int
}

// NewIndicators creates new indicators calculator
func NewIndicators(logger *zap.Logger, vwapWindow, atrPeriod, obiWindow int) *Indicators {
	return &Indicators{
		logger:     logger,
		vwapWindow: vwapWindow,
		atrPeriod:  atrPeriod,
		obiWindow:  obiWindow,
	}
}

// CalculateVWAP calculates Volume Weighted Average Price
func (ind *Indicators) CalculateVWAP(candles []data.Candle) []float64 {
	vwaps := make([]float64, len(candles))
	cumPV := 0.0
	cumVol := 0.0

	for i, candle := range candles {
		tp := (candle.High + candle.Low + candle.Close) / 3.0
		pv := tp * float64(candle.Volume)
		cumPV += pv
		cumVol += float64(candle.Volume)

		if cumVol > 0 {
			vwaps[i] = cumPV / cumVol
		} else {
			vwaps[i] = tp
		}
	}

	return vwaps
}

// CalculateATR calculates Average True Range
func (ind *Indicators) CalculateATR(candles []data.Candle) []float64 {
	atrs := make([]float64, len(candles))
	trs := make([]float64, len(candles))

	for i, candle := range candles {
		var tr float64
		if i == 0 {
			tr = candle.High - candle.Low
		} else {
			prevClose := candles[i-1].Close
			tr = math.Max(
				candle.High-candle.Low,
				math.Max(
					math.Abs(candle.High-prevClose),
					math.Abs(candle.Low-prevClose),
				),
			)
		}
		trs[i] = tr

		if i < ind.atrPeriod-1 {
			sum := 0.0
			for j := 0; j <= i; j++ {
				sum += trs[j]
			}
			atrs[i] = sum / float64(i+1)
		} else {
			sum := 0.0
			for j := i - ind.atrPeriod + 1; j <= i; j++ {
				sum += trs[j]
			}
			atrs[i] = sum / float64(ind.atrPeriod)
		}
	}

	return atrs
}

// CalculateStdDev calculates standard deviation of closes
func (ind *Indicators) CalculateStdDev(closes []float64) float64 {
	if len(closes) == 0 {
		return 0
	}

	// Calculate mean
	mean := 0.0
	for _, c := range closes {
		mean += c
	}
	mean /= float64(len(closes))

	// Calculate variance
	variance := 0.0
	for _, c := range closes {
		diff := c - mean
		variance += diff * diff
	}
	variance /= float64(len(closes))

	return math.Sqrt(variance)
}

// CalculateOBI calculates Order Book Imbalance
func (ind *Indicators) CalculateOBI(bidVolume, askVolume float64) float64 {
	total := bidVolume + askVolume
	if total == 0 {
		return 0
	}
	return (bidVolume - askVolume) / total
}

// CalculateRSI calculates Relative Strength Index using Wilder's Smoothing
func (ind *Indicators) CalculateRSI(closes []float64, period int) float64 {
	if len(closes) < period+1 {
		return 50.0 // Default neutral
	}

	var avgGain, avgLoss float64

	// First calculation: Simple average of first 'period' changes
	for i := 1; i <= period; i++ {
		change := closes[i] - closes[i-1]
		if change > 0 {
			avgGain += change
		} else {
			avgLoss += -change
		}
	}
	avgGain /= float64(period)
	avgLoss /= float64(period)

	// Subsequent calculations: Wilder's Smoothing
	for i := period + 1; i < len(closes); i++ {
		change := closes[i] - closes[i-1]
		var gain, loss float64
		if change > 0 {
			gain = change
		} else {
			loss = -change
		}
		avgGain = (avgGain*float64(period-1) + gain) / float64(period)
		avgLoss = (avgLoss*float64(period-1) + loss) / float64(period)
	}

	if avgLoss == 0 {
		return 100.0
	}

	rs := avgGain / avgLoss
	return 100.0 - (100.0 / (1.0 + rs))
}

// CalculateBollingerBands calculates Bollinger Bands
func (ind *Indicators) CalculateBollingerBands(closes []float64, period int, numStdDev float64) (sma, upper, lower float64) {
	if len(closes) < period {
		return 0, 0, 0
	}

	// Calculate SMA
	sum := 0.0
	for i := len(closes) - period; i < len(closes); i++ {
		sum += closes[i]
	}
	sma = sum / float64(period)

	// Calculate std dev
	variance := 0.0
	for i := len(closes) - period; i < len(closes); i++ {
		diff := closes[i] - sma
		variance += diff * diff
	}
	variance /= float64(period)
	stdDev := math.Sqrt(variance)

	upper = sma + (numStdDev * stdDev)
	lower = sma - (numStdDev * stdDev)

	return sma, upper, lower
}

// CalculateEMA calculates Exponential Moving Average series matching Zerodha Kite / TradingView ta.ema
func (ind *Indicators) CalculateEMA(closes []float64, period int) []float64 {
	if len(closes) == 0 || period <= 0 {
		return nil
	}
	emas := make([]float64, len(closes))
	k := 2.0 / float64(period+1)

	if len(closes) < period {
		emas[0] = closes[0]
		for i := 1; i < len(closes); i++ {
			emas[i] = (closes[i] * k) + (emas[i-1] * (1.0 - k))
		}
		return emas
	}

	// First period bars: calculate cumulative SMA
	sum := 0.0
	for i := 0; i < period; i++ {
		sum += closes[i]
		emas[i] = sum / float64(i+1)
	}

	// From index period onward, apply recursive EMA formula
	for i := period; i < len(closes); i++ {
		emas[i] = (closes[i] * k) + (emas[i-1] * (1.0 - k))
	}

	return emas
}

// CalculateADX computes Wilder's Average Directional Index (ADX) series for trend-regime filtering.
func (ind *Indicators) CalculateADX(candles []data.Candle, period int) []float64 {
	n := len(candles)
	adx := make([]float64, n)
	if n < period*2 || period <= 0 {
		return adx
	}

	tr := make([]float64, n)
	plusDM := make([]float64, n)
	minusDM := make([]float64, n)

	for i := 1; i < n; i++ {
		hl := candles[i].High - candles[i].Low
		hc := math.Abs(candles[i].High - candles[i-1].Close)
		lc := math.Abs(candles[i].Low - candles[i-1].Close)
		tr[i] = math.Max(hl, math.Max(hc, lc))

		up := candles[i].High - candles[i-1].High
		down := candles[i-1].Low - candles[i].Low
		if up > down && up > 0 {
			plusDM[i] = up
		}
		if down > up && down > 0 {
			minusDM[i] = down
		}
	}

	var sTR, sPDM, sMDM float64
	dx := make([]float64, n)
	for i := 1; i < n; i++ {
		if i <= period {
			sTR += tr[i]
			sPDM += plusDM[i]
			sMDM += minusDM[i]
		} else {
			sTR = sTR - sTR/float64(period) + tr[i]
			sPDM = sPDM - sPDM/float64(period) + plusDM[i]
			sMDM = sMDM - sMDM/float64(period) + minusDM[i]
		}
		if i >= period && sTR > 0 {
			pdi := 100.0 * sPDM / sTR
			mdi := 100.0 * sMDM / sTR
			if pdi+mdi > 0 {
				dx[i] = 100.0 * math.Abs(pdi-mdi) / (pdi + mdi)
			}
		}
	}

	var sDX float64
	for i := period; i < n; i++ {
		if i < period*2 {
			sDX += dx[i]
			if i == period*2-1 {
				adx[i] = sDX / float64(period)
			}
		} else {
			adx[i] = (adx[i-1]*float64(period-1) + dx[i]) / float64(period)
		}
	}
	return adx
}

# Reusable trailing signals. A row is (UTC seconds, closes, quote volumes,
# funding rates). All arrays follow the input symbol order.
def total(values):
    result = 0.0
    for v in values:
        result += v
    return result

def points(values):
    order = sorted(values)
    n = len(order)
    out = {}
    for i, v in enumerate(order):
        if v not in out:
            out[v] = i
        if i == n - 1 or v != order[i + 1]:
            out[v] += i + 1 - n
    return out

def features(ctx, bars, rotation):
    p = ctx['params']
    days = int(p['liquidity_days'])
    signal = int(p['momentum_days'])
    risk = int(p['risk_days'])
    volume = {}
    momentum = {}
    carry = {}
    relative = {}
    variance = {}
    for i, symbol in enumerate(ctx['symbols']):
        if min([r[2][i] for r in bars]) <= 0:
            continue
        liquid = total([r[2][i] for r in bars[-6*days:]])
        if liquid < days * p['daily_volume']:
            continue
        volume[symbol] = liquid
        if rotation:
            fast = total([r[2][i] for r in bars[-6*int(p['fast_days']):]])
            slow = total([r[2][i] for r in bars[-6*int(p['slow_days']):]])
            relative[symbol] = fast / slow
        funding = total([r[3][i] for r in bars[-6*int(p['funding_days']):]])
        scaled = funding * 1e10
        carry[symbol] = floor(scaled + 0.5) if scaled >= 0 else ceil(scaled - 0.5)
        momentum[symbol] = bars[-1][1][i] / bars[-1-6*signal][1][i] - 1
        moves = [bars[j][1][i] / bars[j-6][1][i] - 1 for j in range(-1,-6*risk,-6)]
        t = total(moves)
        variance[symbol] = (total([v*v for v in moves]) - t*t/risk)/(risk-1)
    names = list(volume)
    if rotation and 0 < p['max_markets'] < len(names):
        names = sorted(names, key=volume.get, reverse=True)[:int(p['max_markets'])]
    n = max(1,len(names)-1)
    scores = {k:0.0 for k in names}
    factors = [(carry,p['carry']), (momentum,p['momentum'])]
    if rotation:
        factors = [(relative,p['volume'])] + factors
    for values, weight in factors:
        rank = points([values[k] for k in names])
        for k in names:
            scores[k] += weight * rank[values[k]] / n
    return sorted(names,key=scores.get,reverse=True), variance

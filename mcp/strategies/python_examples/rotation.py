
# Check short squeezes at every close. Rebuild the averaged basket at midnight.
def on_bar(ctx):
    bars = ctx['bars']
    p = ctx['params']
    for i, name in enumerate(ctx['symbols']):
        for row in bars[-1-int(p['squeeze_bars']):-1]:
            if row[1][i] > 0 and bars[-1][1][i] >= row[1][i]*(1+p['jump_pct']/100):
                ctx['block'].append(name)
                break
    if ctx['at'] % 86400:
        return None
    benchmark = ctx['symbols'].index('BTCUSDT')
    count = int(p['average_days'])
    longs = int(p['longs'])
    shorts = int(p['shorts'])
    weights = {}
    for age in range(count):
        stop = len(bars) - 6*age
        part = bars[stop-int(p['signal_bars']):stop]
        names, variance = features(ctx,part,True)
        if age == 0:
            eligible = names
            risk = variance
        reference = part[-1-6*int(p['switch_days']):]
        if min([r[1][benchmark] for r in reference]) <= 0:
            if age == 0:
                return {}
            continue
        ret = 100*(part[-1][1][benchmark]/reference[0][1][benchmark]-1)
        fraction = (p['above_pct'] if ret > p['switch_pct'] else p['below_pct'])/100
        if len(names) < longs + shorts:
            continue
        for side, budget in [(names[:longs],fraction),(names[len(names)-shorts:],fraction-1)]:
            for name in side:
                weights[name] = weights.get(name,0) + ctx['gross']*budget/len(side)/count
    targets = {}
    for k,w in weights.items():
        if k not in eligible or abs(w)<1e-14 or (w<0 and k in ctx['block']):
            continue
        vol = 100*sqrt(365.25*max(0,risk[k]))
        if vol > p['vol_limit']:
            w = w * (p['vol_limit']/vol)
        targets[k] = w
    return targets

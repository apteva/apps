
# Evaluate the regime daily. Rebalance immediately if exposure changes.
def on_bar(ctx):
    if ctx['at'] % 86400:
        return None
    bars = ctx['bars']
    p = ctx['params']
    memory = ctx['state']
    i = ctx['symbols'].index('BTCUSDT')
    lookback = 6 * int(p['regime_days'])
    scale = 0.0
    if min([r[1][i] for r in bars[-lookback-1:]]) > 0:
        change = 100 * (bars[-1][1][i]/bars[-1-lookback][1][i]-1)
        scale = 1.0 if change >= p['regime_min_pct'] else p['off_scale']
    changed = memory.get('scale',1.0) != scale
    memory['scale'] = scale
    anchor = (ctx['start']+86399)//86400
    if not changed and (ctx['at']//86400-anchor) % int(p['every_days']):
        return None
    names, variance = features(ctx,bars,False)
    longs = int(p['longs'])
    shorts = int(p['shorts'])
    if len(names) < longs + shorts:
        return {}
    targets = {}
    for side, direction in [(names[:longs],1), (names[len(names)-shorts:],-1)]:
        inverse = {s:1/sqrt(max(0.0001,variance[s])) for s in side}
        budget = direction * ctx['gross'] * scale * len(side)/(longs+shorts)
        for s in side:
            targets[s] = budget * inverse[s]/total(inverse.values())
    return targets

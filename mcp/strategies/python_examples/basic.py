# Buy the strongest symbol if its trailing return is positive.
def on_bar(ctx):
    if ctx['at'] % (4*3600*int(ctx['params']['every_bars'])):
        return None
    bars = ctx['bars']
    scores = {}
    for i, name in enumerate(ctx['symbols']):
        if bars[0][1][i] > 0 and bars[-1][1][i] > 0:
            scores[name] = bars[-1][1][i]/bars[0][1][i]-1
    if not scores:
        return {}
    best = max(scores,key=scores.get)
    ctx['state']['leader'] = best
    if scores[best] > ctx['params']['min_return']:
        return {best:ctx['gross']}
    return {}

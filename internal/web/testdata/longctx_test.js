// review.js の longCtxOf と ctxPeakMin（script_test.go の TestLongCtxOf）。DATA と inP は置き換える
const eq = (got, want) => { if (JSON.stringify(got) !== JSON.stringify(want)){ console.error(`${JSON.stringify(got)} != ${JSON.stringify(want)}`); process.exitCode = 1; } };
const inP = (s, ws, we) => s.start >= ws && s.start < we;
const S = (id, ctx, ctxWindow, o = {}) => ({id, ctx, ctxWindow, start: 100, cost: 1, ...o});
var DATA = [
  S("1m-compacts-near-400k", [40e3, 300e3, 360e3], 1e6),     // 1M のモデルで 400K 近くで要約される会話（半分の 500K には届かない）
  S("1m-short-peak", [20e3, 120e3, 150e3], 1e6, {cost: 2}),  // 200K に届かない
  S("200k-window", [20e3, 90e3, 110e3], 2e5, {cost: 3}),     // 200K のモデルは半分の 100K から
  S("unknown-window", [20e3, 90e3, 110e3], 0, {cost: 4}),    // ウィンドウがわからなければ 100K から
  S("not-grown", [100e3, 300e3, 380e3], 1e6),                // 4 倍に届かない
  S("cheap", [40e3, 300e3, 360e3], 1e6, {cost: 0.4}),
  S("outside", [40e3, 300e3, 360e3], 1e6, {start: 300}),
];
eq(longCtxOf(0, 200).map(s => s.id), ["unknown-window", "200k-window", "1m-compacts-near-400k"]); // 費用の高い順
eq(ctxPeakMin({ctxWindow: 1e6}), 2e5);
eq(ctxPeakMin({ctxWindow: 272e3}), 136e3);
eq(ctxPeakMin({ctxWindow: 2e5}), 1e5);
eq(ctxPeakMin({}), 1e5);

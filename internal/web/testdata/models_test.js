// js/models.js を Node で確かめる（script_test.go の TestModelsView）。前に i18nStub と、ここで使う小物の代わりを置く
const assert = (ok, msg) => { if (!ok){ console.error(msg); process.exitCode = 1; } };
const st = {view: "cal"};
const NOW = new Date(2026, 11, 18, 15), nowMs = () => NOW.getTime(), today0 = () => new Date(NOW);
function addDays(d, n){ d = new Date(d); return new Date(d.getFullYear(), d.getMonth(), d.getDate() + n); }
const day = n => addDays(new Date(2026, 11, 18), n).getTime() / 1000; // 12 月 18 日から n 日
let DATA = [{start: day(0) + 3600, end: day(0) + 7200, models: [["claude-opus-5-5-20261101", 3], ["claude-opus-5-5", 1]]}, {start: day(-1), end: day(-1) + 60, models: [["claude-opus-5-5", 2]]},
  {start: day(-40), end: day(-40) + 60, models: [["claude-opus-5-5", 2]]}];
let META = {prices: {asOf: "2026-12"}, models: {days: 30,
  catalog: [
    {id: "claude-opus-5-5", provider: "Anthropic", family: "opus", class: 3, rates: [4, 20, 5, 8, 0.2], window: 1e6, current: true},
    {id: "claude-sonnet-5-5", provider: "Anthropic", family: "sonnet", class: 2, rates: [2, 10, 2.5, 4, 0.1], window: 1e6, current: true},
    {id: "claude-haiku-4-5", provider: "Anthropic", family: "haiku", class: 1, rates: [1, 5, 1.25, 2, 0.1], current: false},
    {id: "gpt-6.3-astra", provider: "OpenAI", family: "astra", class: 4, rates: [8, 40, 10, 10, 0.4], current: true},
    {id: "bad", provider: "OpenAI", class: 1, rates: "x"}],
  use: [
    {day: day(-31), model: "claude-opus-5-5", key: "claude-opus-5-5", cost: 100, responses: 1, in: 0, out: 0, cw: 0, cw1h: 0, cr: 0},
    {day: day(-29), model: "claude-opus-5-5-20261101", key: "claude-opus-5-5", cost: 6, responses: 10, sessions: 2, in: 100, out: 100, cw: 0, cw1h: 0, cr: 800},
    {day: day(-1), model: "claude-opus-5-5", key: "claude-opus-5-5", cost: 2, responses: 5, sessions: 1, in: 0, out: 0, cw: 0, cw1h: 0, cr: 0},
    {day: day(0), model: "claude-sonnet-5-5\"><img src=x onerror=alert(1)>", key: "claude-sonnet-5-5", cost: 2, responses: 4, sessions: 1, in: 0, out: 0, cw: 0, cw1h: 0, cr: 0},
    {day: day(0), model: "<b>auto</b>", key: "", credits: 3, responses: 2}, {day: day(-2), model: "<b>auto</b>", key: "", credits: 1, responses: 1}]}};
const esc = s => String(s ?? "").replace(/[&<>"']/g, c => ({"&":"&amp;","<":"&lt;",">":"&gt;",'"':"&quot;","'":"&#39;"}[c]));
const tipAttr = (...l) => ` data-tip="${esc(l.flat().filter(Boolean).join("\n"))}"`;
const usd = v => "$" + v.toFixed(2), commas = n => String(n), cr = v => `${v} credits`, tok = n => String(n), plural = (n, one) => `${n} ${one}s`, LSEP = () => ", ";
const records = (src, what) => src === "Claude Code" && what === "outputs", md = () => "day", say = (s, then) => `<p>${esc(s)}</p>` + (then ? `<p>${esc(then)}</p>` : ""), fx = s => `<code>${esc(s)}</code>`, ico = () => "", store = {get: (k, d) => d};
//@models.js
const D = modData();
assert(D.list.length === 3 && !D.list.some(x => x.m.id === "claude-haiku-4-5" || x.m.id === "bad"), "list: current models and the used ones only, no bad rows: " + D.list.map(x => x.m.id));
const op = D.list.find(x => x.m.id === "claude-opus-5-5"), so = D.list.find(x => x.m.id === "claude-sonnet-5-5");
assert(op.a.cost === 8 && op.a.responses === 15 && op.rank === 1 && so.rank === 2, "rows of one key in the last 30 days add up (day -31 left out) and rank by cost: " + JSON.stringify(op.a));
assert(op.a.sessions === 2 && so.a.sessions === 0, "sessions in the window with a response from the model, once each: " + op.a.sessions);
assert(D.main === op, "main model is the most used one");
// 配分は入力 10%・出力 10%・キャッシュ読み込み 80%：opus = 0.4 + 2 + 0.16 = 2.56
assert(Math.abs(op.eff - 2.56) < 1e-9, "price on the mix: " + op.eff);
assert(Math.abs(so.eff / op.eff - 0.5) < 1e-9, "multiplier vs main: " + so.eff / op.eff);
assert(D.unpriced.length === 1 && D.unpriced[0].model === "<b>auto</b>" && D.unpriced[0].credits === 4, "models not in the price table are kept apart and add up by model");
const html = modMap(D) + modTable(D) + modUnpriced(D) + modSay(D);
assert(!/<img|<b>auto/.test(html), "model IDs from history are escaped");
assert((html.match(/class="mdrk"/g) || []).length === 2, "top used models are marked in the table");
assert(/×0\.50/.test(html), "the multiplier is shown");
// 自分の結果：応答の 80% 以上が 1 つのモデルのセッションだけを数える
{ const SO = "claude-sonnet-5-5\"><img src=x onerror=alert(1)>", OP = "claude-opus-5-5-20261101", keep = DATA;
  DATA = [{start: day(-3), source: "Claude Code", models: [[OP, 9], [SO, 1]], cost: 2, nPrompts: 4, corrections: 1, interrupts: 0, outputs: {commits: 1}},
    {start: day(-2), source: "Claude Code", models: [["claude-opus-5-5", 1]], cost: 4, nPrompts: 2, corrections: 0, interrupts: 1, outputs: {ranCommits: 2, commits: 1}},
    {start: day(-1), source: "Claude Code", models: [[OP, 3]], cost: 6, nPrompts: 10, corrections: 0, interrupts: 0, outputs: {}, prs: [{n: 1}]},
    {start: day(-1), models: [[OP, 5], [SO, 5]], cost: 9, nPrompts: 1, outputs: {commits: 9}},
    {start: day(0), source: "Codex", models: [[SO, 4]], cost: 1, nPrompts: 1, outputs: {}}, {start: day(0), source: "Codex", models: [[SO, 4]], cost: 1, nPrompts: 1, outputs: {commits: 1}}, {start: day(0), source: "Codex", models: [[SO, 4]], cost: 1, nPrompts: 1, outputs: {}},
    {start: day(0), models: [["<b>auto</b>", 3]], nPrompts: 1, outputs: {}},
    {start: day(-40), models: [[OP, 3]], cost: 50, nPrompts: 1, outputs: {commits: 5}}];
  const P = modPerfData(D), a = P.by.get("claude-opus-5-5"), b = P.by.get("claude-sonnet-5-5");
  assert(a && a.n === 3 && a.on === 3 && a.onCost === 12 && a.commits === 3 && a.done === 3 && a.np === 16 && a.fix === 2, "sessions of one model count, commits take the larger of the two counts: " + JSON.stringify(a));
  assert(b && b.n === 3 && b.on === 0 && b.commits === 0 && P.mixed === 1, "a 50/50 session is left out as mixed; commits count only where the agent records them; a session with only unpriced models is not mixed: " + P.mixed);
  assert(modMed([6, 2, 4]) === 4 && modMed([1, 2, 3, 10]) === 2.5 && modMed([]) === null, "median");
  const h = modPerf(D);
  assert(/\$4\.00/.test(h) && /100%/.test(h) && /13%/.test(h) && /your main model/.test(h), "cost per commit, share with a commit or PR, corrections: " + h.replace(/<[^>]+>/g, " ").replace(/\s+/g, " "));
  assert(!/lowest cost per commit|Per commit,/.test(h), "no comparison line when only one model has commits recorded");
  assert(/Not recorded/.test(h) && !/<img/.test(h), "a model used only by agents that don't record commits shows Not recorded, not 0%, and IDs are escaped");
  // 記録するエージェントで、安いモデル：読み取りの文に出る（sonnet はコミット 1 件に $3、opus は $4 で ×0.75）
  DATA.slice(4, 7).forEach(x => x.source = "Claude Code");
  { const g = modPerf(D).replace(/<[^>]+>/g, " ").replace(/\s+/g, " ");
    assert(/Per commit, sonnet-5-5 cost ×0\.75 of opus-5-5 \(\$3\.00 vs \$4\.00\)/.test(g) && /×0\.75 of your main model/.test(g), "the headline compares the cheapest other model per commit with the main one: " + g); }
  DATA.slice(4, 7).forEach(x => x.cost = 2);
  assert(/opus-5-5, your main model, has the lowest cost per commit \(\$4\.00\)/.test(modPerf(D)), "when the main model is cheapest per commit, the line says so");
  // クレジットだけのモデル：費用の代わりに理由を出す
  DATA.slice(4, 7).forEach(x => { x.cost = 0; x.credits = 2; });
  assert(/Credits only, no estimated cost/.test(modPerf(D)), "a model with credits only says why its cost is missing");
  DATA.splice(4, 2); { const g = modPerf(D);
    assert(/Fewer than 3 sessions, so not compared: sonnet-5-5/.test(g) && (g.match(/<tr class/g) || []).length === 1, "a model with fewer than 3 sessions is listed under the table, not as a row"); }
  DATA = keep; }
// 使った記録がないとき：入力 3 : 出力 1 で比べる
META.models.use = []; const E = modData();
assert(!E.own && E.used.length === 0 && Math.abs(E.list.find(x => x.m.id === "claude-opus-5-5").eff - 8) < 1e-9, "default mix 3:1");
// 使っていない現行のモデルは、たたんだ表に
META.models.use = [{day: day(0), model: "claude-opus-5-5", key: "claude-opus-5-5", cost: 1, responses: 1, in: 1, out: 1, cw: 0, cw1h: 0, cr: 0}];
{ const h = modTable(modData()); assert(/<details class="mdmore">/.test(h) && h.indexOf("opus-5-5") < h.indexOf("<details") && h.indexOf("sonnet-5-5") > h.indexOf("<details"), "unused current models are in the folded table"); }
// 形の合わない行（作り込んだ META）でも描け、モデル ID の文字は文字のまま
META.models.catalog.push({id: "claude-x\"><img src=x>", provider: "Anthropic", class: 2, kind: "__proto__", rates: [1, 1, 1, 1, 1], current: true},
  {id: "nan-class", provider: "OpenAI", class: "x", rates: [1, 1, 1, 1, 1], current: true}, {id: "zero", provider: "OpenAI", class: 1, rates: [0, 0, 0, 0, 0], current: true});
META.models.use.push({day: day(0), model: "\u202e" + "A".repeat(5000), key: "", credits: 1, responses: 1});
try { const F = modData(), h = modMap(F) + modTable(F) + modUnpriced(F) + modSay(F);
  assert(!/<img/.test(h) && !/nan-class/.test(h) && !/NaN/.test(h), "odd catalog rows are dropped or escaped");
  assert(!F.list.some(x => x.m.id === "zero" && /cx=/.test(modMap({...F, list: [x]}))), "a model priced 0 is not on the log axis");
} catch(e){ assert(false, "odd catalog rows throw: " + e.message); }

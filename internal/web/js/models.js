// モデルの表示：料金表のモデルを「価格 × ラインナップの位置」の図に置き、直近 30 日の自分の使い方を重ねる。下の表で特徴・向き不向き・料金・倍率を並べる。
// 中身は kiroku が Go で作る META.models（catalog: 料金表から作ったモデルの一覧、use: 直近の日数のモデルごとの使い方）。
// 位置（class）は提供元のラインナップの中での位置で、ベンチマークの点数ではない（kiroku はベンチマークを持たない）。
// モデル ID は履歴から来る文字なので、どれも esc を通して出す
const MODEL_TOP = 3; // 強調する、よく使ったモデルの数
const modOn = () => !!(META && META.models && Array.isArray(META.models.catalog) && META.models.catalog.length);
// 料金の並び（Prices と同じ）：入力, 出力, キャッシュ書き込み(5分), キャッシュ書き込み(1時間), キャッシュ読み込み
const MOD_PARTS = ["in", "out", "cw", "cw1h", "cr"];
const modNum = v => typeof v === "number" && isFinite(v) && v >= 0 ? v : 0;
const modRates = m => Array.isArray(m && m.rates) && m.rates.length === 5 ? m.rates.map(modNum) : null;
const modOK = m => m && typeof m.id === "string" && [1, 2, 3, 4].includes(m.class) && typeof m.provider === "string" && !!modRates(m); // 形の合う行だけ（Go が作るが、念のため）
// modData は、図と表に使う形にまとめる。use の行は料金表のキー（key）ごとに足す（同じモデルの日付の付いた ID などを 1 つに）
// 直近の日数は、画面の時計（nowMs。デモの時刻ずらしと、期間だけのファイルも同じ）の今日から数える。今日を含めて days 日
function modData(){
  const M = META.models, days = modNum(M.days) || 30, cat = M.catalog.filter(modOK);
  const to = nowMs() / 1000, from = addDays(today0(), -(days - 1)).getTime() / 1000;
  const use = Array.isArray(M.use) ? M.use.filter(u => u && typeof u.model === "string" && modNum(u.day) >= from && modNum(u.day) < to) : [];
  const by = new Map(), un = new Map(), keyOf = new Map();
  for (const u of use){
    const k = typeof u.key === "string" && cat.some(m => m.id === u.key) ? u.key : "";
    keyOf.set(u.model, k || null);
    const a = (k ? by : un).get(k || u.model) || {model: u.model, cost: 0, credits: 0, responses: 0, sessions: 0, in: 0, out: 0, cw: 0, cw1h: 0, cr: 0};
    ["cost", "credits", "responses", ...MOD_PARTS].forEach(f => a[f] += modNum(u[f])); (k ? by : un).set(k || u.model, a);
  }
  // セッションの数：期間にかかるセッションのうち、そのモデルの応答があったもの（モデル ID は使い方の行で料金表のキーに直す）
  DATA.forEach(s => { if (s.end < from || s.start >= to) return;
    new Set((s.models || []).map(r => keyOf.get(String(r[0]))).filter(Boolean)).forEach(k => by.get(k).sessions++); });
  const unpriced = [...un.values()];
  const tot = {cost: 0, tokens: 0}, mix = {in: 0, out: 0, cw: 0, cw1h: 0, cr: 0};
  by.forEach(a => { tot.cost += a.cost; MOD_PARTS.forEach(f => { mix[f] += a[f]; tot.tokens += a[f]; }); });
  // 配分：直近の自分のトークンの内訳。なければ入力 3 : 出力 1（よく使われる目安）
  const own = tot.tokens > 0, w = own ? MOD_PARTS.map(f => mix[f] / tot.tokens) : [0.75, 0.25, 0, 0, 0];
  const eff = m => modRates(m).reduce((s, r, i) => s + r * w[i], 0);
  // よく使った順：推定費用、同じならトークン、応答の数
  const used = [...by.entries()].map(([k, a]) => ({k, a, tk: MOD_PARTS.reduce((s, f) => s + a[f], 0)})).filter(x => x.a.cost > 0 || x.tk > 0 || x.a.credits > 0)
    .sort((x, y) => y.a.cost - x.a.cost || y.tk - x.tk || y.a.responses - x.a.responses);
  const rank = new Map(used.map((x, i) => [x.k, i + 1]));
  const list = cat.filter(m => m.current || rank.has(m.id)).map(m => ({m, a: by.get(m.id) || null, rank: rank.get(m.id) || 0, eff: eff(m)}));
  const main = list.find(x => x.rank === 1) || list.find(x => x.m.id === "claude-sonnet-5-5") || list.find(x => x.m.class === 2) || list[0];
  return {list, used, main, tot, w, own, unpriced, from, to, days, keyOf};
}
// ラインナップの位置の名前と、向き不向き（位置と特化の種類で決まる一般的な目安。モデルごとの評価ではない）
const MOD_CLASS = () => ({1: t("Fast"), 2: t("Balanced"), 3: t("High"), 4: t("Flagship")});
function modFit(m){
  const K = {
    reasoning: [t("Problems that need long, careful reasoning"), t("Interactive work: slow, and the price per token is very high")],
    security: [t("Security work (the provider's specialized model)"), t("General coding: priced above general models in the same position")],
    coding: [t("Coding agents (tuned for coding)"), t("Work other than coding")],
  }, k = typeof m.kind === "string" && Object.hasOwn(K, m.kind) ? K[m.kind] : null; // 決まった値だけを引く（"__proto__" などを表の名前に取らない）
  if (k) return k;
  const C = {
    4: [t("The hardest, longest tasks: design across many files, difficult debugging, work that must be right the first time"), t("Routine edits and quick questions: the highest price, and often slower")],
    3: [t("Coding that needs strong reasoning: features, refactors, reviews"), t("High-volume or simple tasks where a cheaper model is enough")],
    2: [t("Most everyday tasks at a lower price: edits, tests, explanations"), t("The hardest problems, where a stronger model saves retries")],
    1: [t("Fast, high-volume, simple tasks: summaries, classification, small edits, subagents"), t("Complex reasoning and large changes")],
  };
  return Object.hasOwn(C, m.class) ? C[m.class] : ["", ""];
}
const MOD_KIND = () => ({reasoning: t("Deep reasoning"), security: t("Security"), coding: t("Coding")});
const modKind = m => { const K = MOD_KIND(); return typeof m.kind === "string" && Object.hasOwn(K, m.kind) ? K[m.kind] : ""; };
const modName = id => String(id).replace(/^claude-/, "");
const modX = v => v >= 10 ? `×${Math.round(v)}` : v >= 1 ? `×${v.toFixed(1)}` : `×${v.toFixed(2)}`;
const modP = v => v >= 10 ? `$${Math.round(v)}` : v >= 1 ? `$${Number.isInteger(v) ? v : v.toFixed(1)}` : v >= 0.1 ? `$${v.toFixed(2)}` : `$${v.toFixed(3)}`; // 100 万トークンあたりの料金
const modWin = w => !w ? "—" : w >= 1e6 ? `${w / 1e6}M` : `${Math.round(w / 1e3)}K`;
// modMap は、価格（横・対数）とラインナップの位置（縦）の図。点の大きさは直近の推定費用の割合、よく使った上位は輪と順位で強調する
function modMap(D){
  const xs = D.list.filter(x => x.eff > 1e-6); if (!xs.length) return ""; // 料金が 0 のもの（--prices で 0 にしたものなど）は対数の軸に置けない
  const W = 780, H = 380, L = 112, R = 28, T = 20, B = 52, lo = Math.log10(Math.min(...xs.map(x => x.eff)) / 1.6), hi = Math.log10(Math.max(...xs.map(x => x.eff)) * 1.6);
  const X = v => L + (W - L - R) * (Math.log10(v) - lo) / ((hi - lo) || 1), band = (H - T - B) / 4, Yc = c => T + band * (4 - c) + band / 2;
  const ticks = [0.01, 0.03, 0.1, 0.3, 1, 3, 10, 30, 100, 300].filter(v => Math.log10(v) >= lo && Math.log10(v) <= hi);
  const grid = ticks.map(v => `<g class="itk"><line x1="${X(v).toFixed(1)}" x2="${X(v).toFixed(1)}" y1="${T}" y2="${H - B}"/><text class="mdxt" x="${X(v).toFixed(1)}" y="${H - B + 16}">${esc(modP(v))}</text></g>`).join("")
    + [1, 2, 3, 4].map(c => `<g class="itk"><line x1="${L}" x2="${W - R}" y1="${(T + band * (4 - c)).toFixed(1)}" y2="${(T + band * (4 - c)).toFixed(1)}"/><text x="${L - 8}" y="${(Yc(c) + 4).toFixed(1)}">${esc(MOD_CLASS()[c])}</text></g>`).join("");
  // 同じ位置・同じ提供元の点は、縦に少しずつずらす（重ならないように）
  const slot = new Map(), place = xs.map(x => { const k = x.m.class + "/" + x.m.provider, i = slot.get(k) || 0; slot.set(k, i + 1);
    const off = (x.m.provider === "Anthropic" ? -1 : 1) * band * (0.12 + 0.13 * (i % 3)); return {...x, cx: X(x.eff), cy: Yc(x.m.class) + off}; });
  const share = x => D.tot.cost > 0 && x.a ? x.a.cost / D.tot.cost : 0;
  // 名前の札は、よく使った順に置き、先に置いた札と重なれば上下にずらす。使っていないモデルの札は、置けなければ出さない（ツールチップと表にある）
  // 点（と主なモデルの線の札）も避ける。自分の点は札が r + 5 から始まるので重ならない
  const rad = x => x.rank ? 6 + 18 * Math.sqrt(share(x)) : 4.5, cw = 7.2, labAt = new Map(), isMain = x => !!D.main && x.m.id === D.main.m.id;
  const boxes = place.map(x => [x.cx - rad(x), x.cy - rad(x), x.cx + rad(x), x.cy + rad(x), x.m.id]);
  if (D.main && D.main.eff > 0) boxes.push([X(D.main.eff), H - B - 18, X(D.main.eff) + 110, H - B, ""]);
  place.slice().sort((a, b) => (a.rank || 1e9) - (b.rank || 1e9)).forEach(x => {
    const top = x.rank && x.rank <= MODEL_TOP, r = rad(x), text = `${top ? `#${x.rank} ` : ""}${modName(x.m.id)}`, w = text.length * (top ? 8.4 : cw), right = x.cx < W - 170;
    const x0 = right ? x.cx + r + 5 : x.cx - r - 5 - w;
    for (const dy of [0, -13, 13, -26, 26]){ const y = x.cy + 4 + dy, b = [x0, y - 11, x0 + w, y + 2];
      if (b[0] < L || b[2] > W || boxes.some(o => o[4] !== x.m.id && b[0] < o[2] && o[0] < b[2] && b[1] < o[3] && o[1] < b[3])) continue;
      b.push(x.m.id); boxes.push(b); labAt.set(x, {text, y, right, r, top}); return; }
    if (x.rank) labAt.set(x, {text, y: x.cy + 4, right, r, top}); });
  const dots = place.sort((a, b) => (a.rank ? 1 : 0) - (b.rank ? 1 : 0) || share(b) - share(a)).map(x => {
    const top = x.rank && x.rank <= MODEL_TOP, r = rad(x), pc = Math.round(share(x) * 100);
    const cls = `mdd ${x.m.provider === "Anthropic" ? "mda" : "mdo"}${x.rank ? " used" : ""}${top ? " top" : ""}${isMain(x) ? " main" : ""}`;
    const tip = tipAttr(modName(x.m.id), `${x.m.provider} · ${MOD_CLASS()[x.m.class]}${modKind(x.m) ? ` · ${modKind(x.m)}` : ""}`, t("{p} per 1M tokens on your mix", {p: modP(x.eff)}), D.main && !isMain(x) ? t("{x} your main model", {x: modX(x.eff / D.main.eff)}) : "",
      x.a ? t("Last {n} days: {cost} ({pc}% of cost), {r} responses", {n: D.days, cost: usd(x.a.cost), pc, r: commas(x.a.responses)}) : t("Not used in the last {n} days", {n: D.days}));
    const L0 = labAt.get(x), lab = L0 ? `<text class="mdl${top ? " top" : ""}" x="${(x.cx + (L0.right ? r + 5 : -r - 5)).toFixed(1)}" y="${L0.y.toFixed(1)}" text-anchor="${L0.right ? "start" : "end"}">${esc(L0.text)}</text>` : "";
    return `<g class="${cls}"><circle cx="${x.cx.toFixed(1)}" cy="${x.cy.toFixed(1)}" r="${r.toFixed(1)}"${tip}/>${lab}</g>`; }).join("");
  const ref = D.main && D.main.eff > 0 ? `<line class="mdref" x1="${X(D.main.eff).toFixed(1)}" x2="${X(D.main.eff).toFixed(1)}" y1="${T}" y2="${H - B}"/><text class="mdrefl" x="${(X(D.main.eff) + 4).toFixed(1)}" y="${H - B - 6}">${esc(t("×1 = {m}", {m: modName(D.main.m.id)}))}</text>` : "";
  const yax = `<text class="mdax" transform="translate(14 ${((T + H - B) / 2).toFixed(1)}) rotate(-90)">${esc(t("Lineup position (not a benchmark)"))}</text>`;
  const axis = yax + `<text class="mdax" x="${((L + W - R) / 2).toFixed(1)}" y="${H - 8}">${esc(D.own ? t("Price per 1M tokens on your token mix (log scale)") : t("Price per 1M tokens, 3 input : 1 output (log scale)"))}</text>`;
  const aria = t("Models by price and lineup position: {list}", {list: place.map(x => `${modName(x.m.id)} ${modP(x.eff)}${x.rank ? ` #${x.rank}` : ""}`).join(LSEP())});
  const key = `<p class="mdkey"><span><i class="mdk mda"></i>Anthropic</span><span><i class="mdk mdo"></i>OpenAI</span><span><i class="mdk used"></i>${esc(t("Used in the last {d} days (size: share of estimated cost)", {d: D.days}))}</span><span><i class="mdk top"></i>${esc(t("Ring and #: the {n} you used most", {n: MODEL_TOP}))}</span><span><i class="mdk off"></i>${esc(t("Not used recently"))}</span></p>`;
  return `<figure class="insfig mdmap"><svg viewBox="0 0 ${W} ${H}" role="img" aria-label="${esc(aria)}">${grid}${ref}${dots}${axis}</svg>${key}</figure>`;
}
// modTable は、モデルごとの特徴・向き不向き・料金・倍率・直近の使い方の表。使ったものを先に（よく使った順）、残りは提供元・位置の順
function modTable(D){
  const rows = D.list.slice().sort((a, b) => (a.rank || 1e9) - (b.rank || 1e9) || (a.m.provider < b.m.provider ? -1 : a.m.provider > b.m.provider ? 1 : 0) || b.m.class - a.m.class || b.eff - a.eff);
  const head = [t("Model"), t("Last {n} days", {n: D.days}), t("Lineup position"), t("Context"), t("Input / output per 1M"), t("Your mix per 1M"), t("vs main"), t("Good for"), t("Less suited to")];
  const td = (i, cls, h) => `<td${cls ? ` class="${cls}"` : ""} data-l="${esc(head[i])}">${h}</td>`; // data-l：狭い画面のカードで、値の上に欄の名前を出す
  const row = x => { const m = x.m, r = modRates(m), [good, bad] = modFit(m), top = x.rank && x.rank <= MODEL_TOP, pc = D.tot.cost > 0 && x.a ? Math.round(x.a.cost * 100 / D.tot.cost) : 0;
    const long = m.long && m.over ? `<span class="mdsub">${esc(t("Over {n} tokens per prompt: {i} / {o}", {n: tok(m.over), i: modP(modNum(m.long[0])), o: modP(modNum(m.long[1]))}))}</span>` : "";
    const mult = D.main && D.main.eff > 0 ? (x.m.id === D.main.m.id ? `<b>×1</b><span class="mdsub">${esc(t("your main model"))}</span>` : `<b>${esc(modX(x.eff / D.main.eff))}</b>`) : "—";
    const last = x.a ? `${x.a.cost > 0 ? `<b>${esc(usd(x.a.cost))}</b>${D.tot.cost > 0 ? ` <span class="mdpc">${pc}%</span>` : ""}` : ""}<span class="mdsub">${esc([x.a.responses ? t("{r} responses", {r: commas(x.a.responses)}) : "", x.a.sessions ? plural(x.a.sessions, "session") : ""].filter(Boolean).join(" · "))}</span>${x.a.responses && x.a.cost > 0 ? `<span class="mdsub">${esc(t("{c} per response", {c: usd(x.a.cost / x.a.responses)}))}</span>` : ""}${x.a.credits ? `<span class="${x.a.cost > 0 ? "mdsub" : ""}">${esc(cr(x.a.credits))}</span>` : ""}`
      : `<span class="prnone">—</span>`;
    return `<tr class="${top ? "mdtop" : x.rank ? "mdused" : ""}"><th scope="row"><span class="mdn">${top ? `<span class="mdrk">#${x.rank}</span>` : ""}<span class="mono">${esc(modName(m.id))}</span></span><span class="mdsub">${esc(m.provider)}${m.current ? "" : ` · ${esc(m.retired ? t("retired {d}", {d: m.retired}) : t("older version"))}`}</span></th>${td(1, "mdnum mdlast", last)}
      ${td(2, "", `${esc(MOD_CLASS()[m.class] || "—")}${modKind(m) ? `<span class="mdsub">${esc(modKind(m))}</span>` : ""}`)}${td(3, "mdnum", esc(modWin(modNum(m.window))))}
      ${td(4, "mdnum", `${esc(modP(r[0]))} / ${esc(modP(r[1]))}<span class="mdsub">${esc(t("cache read {p}", {p: modP(r[4])}))}</span>${long}`)}
      ${td(5, "mdnum", `<b>${esc(modP(x.eff))}</b>`)}${td(6, "mdnum", mult)}${td(7, "mdfit", esc(good))}${td(8, "mdfit", esc(bad))}</tr>`; };
  // 使ったモデルを表に、使っていない現行のモデルはたたんだ表に（狭い画面でページが長くなりすぎないように）
  const tbl = xs => `<div class="mdscroll"><table class="mdtable"><thead><tr>${head.map(h => `<th scope="col">${esc(h)}</th>`).join("")}</tr></thead><tbody>${xs.map(row).join("")}</tbody></table></div>`;
  const used = rows.filter(x => x.rank), rest = rows.filter(x => !x.rank);
  return (used.length ? tbl(used) : "") + (rest.length ? (used.length ? `<details class="mdmore"><summary>${ico("caret", "dsc")}${esc(t("Other current models ({n})", {n: rest.length}))}</summary>${tbl(rest)}</details>` : tbl(rest)) : "");
}
// 自分の結果：期間中に始まったセッションを、主に使ったモデルに数える。メインの応答（s.models。サブエージェントは別）の 80% 以上が 1 つのモデルのときだけで、混ざったセッションは数えない
const MOD_SHARE = 0.8, MOD_MIN = 3; // MOD_MIN より少ないセッションの値は出さない（数が少なすぎて比べられない）
const modMed = xs => { if (!xs.length) return null; const a = xs.slice().sort((x, y) => x - y), h = a.length >> 1; return a.length % 2 ? a[h] : (a[h - 1] + a[h]) / 2; };
function modPerfData(D){
  const by = new Map(); let mixed = 0;
  DATA.forEach(s => { if (!(s.start >= D.from && s.start < D.to)) return;
    let all = 0; const per = new Map();
    (Array.isArray(s.models) ? s.models : []).forEach(r => { const n = Array.isArray(r) ? modNum(r[1]) : 0, k = Array.isArray(r) ? D.keyOf.get(String(r[0])) : null; all += n; if (k) per.set(k, (per.get(k) || 0) + n); });
    const top = [...per].sort((a, b) => b[1] - a[1])[0];
    if (!top) return; // 料金表のモデルの応答がない（Kiro の auto だけなど）
    if (top[1] < all * MOD_SHARE){ mixed++; return; }
    const o = s.outputs || {}, c = Math.max(modNum(o.commits), modNum(o.ranCommits)), cost = modNum(s.cost);
    const a = by.get(top[0]) || {n: 0, costs: [], credits: 0, np: 0, fix: 0, on: 0, onCost: 0, commits: 0, done: 0};
    a.n++; if (cost > 0) a.costs.push(cost); a.credits += modNum(s.credits); a.np += modNum(s.nPrompts); a.fix += modNum(s.corrections) + modNum(s.interrupts);
    // コミットと PR は、それを記録するエージェント（Claude Code）のセッションだけで数える（記録しないエージェントを「0」と読ませない）
    if (records(s.source, "outputs")){ a.on++; a.onCost += cost; a.commits += c; if (c > 0 || modNum(o.prs) > 0 || Array.isArray(s.prs) && s.prs.length) a.done++; }
    by.set(top[0], a); });
  // 比べられる値：MOD_MIN 以上のセッションがあるときだけ。コミットの値は、記録するエージェントのセッションが MOD_MIN 以上あるときだけ
  by.forEach(a => { const ok = a.n >= MOD_MIN, out = ok && a.on >= MOD_MIN;
    Object.assign(a, {ok, out, cpc: out && a.commits > 0 && a.onCost > 0 ? a.onCost / a.commits : null, doneP: out ? Math.round(a.done * 100 / a.on) : null,
      fixP: ok && a.np > 0 ? Math.round(a.fix * 100 / a.np) : null, med: ok ? modMed(a.costs) : null}); });
  return {by, mixed};
}
// modPerfSay は、結果の表の読み取り（1 文）：主なモデルと、コミットあたりの費用がいちばん低いほかのモデルを比べる。どちらかの値がなければ出さない
function modPerfSay(D, P, rows){
  const m = P.by.get(D.main.m.id); if (!m || m.cpc == null) return "";
  const xs = rows.map(x => [x, P.by.get(x.m.id)]).filter(([x, a]) => x.m.id !== D.main.m.id && a.cpc != null).sort((p, q) => p[1].cpc - q[1].cpc);
  if (!xs.length) return "";
  const [x, a] = xs[0], main = modName(D.main.m.id);
  if (a.cpc >= m.cpc) return say(t("{m}, your main model, has the lowest cost per commit ({c}) of the models with enough sessions", {m: main, c: usd(m.cpc)}));
  return say(t("Per commit, {m} cost {x} of {main} ({c} vs {cm}). Sessions with a commit or PR: {p}% vs {pm}%; prompts with corrections or interruptions: {f}% vs {fm}%", {m: modName(x.m.id), x: modX(a.cpc / m.cpc), main, c: usd(a.cpc), cm: usd(m.cpc), p: a.doneP, pm: m.doneP, f: a.fixP ?? "—", fm: m.fixP ?? "—"}));
}
// modPerf は、使ったモデルごとの自分の結果の表。ベンチマークの代わりに、自分の仕事でどうだったか。比べられるだけのセッションがあるモデルだけを行にする
function modPerf(D){
  const xs = D.list.filter(x => x.rank).sort((a, b) => a.rank - b.rank);
  if (!xs.length) return "";
  const P = modPerfData(D), dash = `<span class="prnone">—</span>`, norec = `<span class="prnone">${esc(t("Not recorded"))}</span>`;
  const rows = xs.filter(x => { const a = P.by.get(x.m.id); return a && a.ok; }), few = xs.filter(x => !rows.includes(x));
  const ref = (P.by.get(D.main.m.id) || {}).cpc;
  const head = [t("Model"), t("Cost per commit"), t("Sessions with a commit or PR"), t("Prompts with corrections or interruptions"), t("Median cost per session"), t("Sessions counted")];
  const td = (i, h) => `<td class="mdnum" data-l="${esc(head[i])}">${h}</td>`;
  const row = x => { const a = P.by.get(x.m.id), isMain = x.m.id === D.main.m.id;
    const vs = a.cpc != null && ref ? `<span class="mdsub">${esc(isMain ? t("your main model") : t("{x} of your main model", {x: modX(a.cpc / ref)}))}</span>` : "";
    return `<tr class="${x.rank <= MODEL_TOP ? "mdtop" : "mdused"}"><th scope="row"><span class="mdn">${x.rank <= MODEL_TOP ? `<span class="mdrk">#${x.rank}</span>` : ""}<span class="mono">${esc(modName(x.m.id))}</span></span></th>
      ${td(1, a.cpc != null ? `<b>${esc(usd(a.cpc))}</b>${vs}` : a.on ? dash : norec)}${td(2, a.doneP != null ? `${a.doneP}%` : a.on ? dash : norec)}
      ${td(3, a.fixP != null ? `${a.fixP}%` : dash)}${td(4, a.med != null ? esc(usd(a.med)) : a.credits > 0 ? `<span class="prnone">${esc(t("Credits only, no estimated cost"))}</span>` : dash)}
      ${td(5, esc(commas(a.n)))}</tr>`; };
  const fewH = few.length ? `<p class="note">${esc(t("Fewer than {k} sessions, so not compared: {list}", {k: MOD_MIN, list: few.map(x => modName(x.m.id)).join(LSEP())}))}</p>` : "";
  return `<h3>${esc(t("Your results by model (last {n} days)", {n: D.days}))}</h3>
    ${modPerfSay(D, P, rows)}
    <p class="note">${esc(t(P.mixed ? "A session counts for a model when that model wrote at least {p}% of its responses (subagents not included); {m} sessions that mixed models are left out." : "A session counts for a model when that model wrote at least {p}% of its responses (subagents not included).", {p: Math.round(MOD_SHARE * 100), m: commas(P.mixed)}))}</p>
    ${rows.length ? `<div class="mdscroll"><table class="mdtable mdperf"><thead><tr>${head.map(h => `<th scope="col">${esc(h)}</th>`).join("")}</tr></thead><tbody>${rows.map(row).join("")}</tbody></table></div>` : ""}${fewH}
    <p class="note">${esc(t("This is not a controlled comparison: you likely give different models different kinds of work, so a cheaper or less corrected model may just have had easier tasks. Commits and pull requests are those the agent ran, counted only in sessions of agents that record them (Claude Code)."))}</p>`;
}
// modUnpriced は、料金表にないモデル（Kiro の auto など）の直近の使い方。図と倍率には入れられない
function modUnpriced(D){
  const xs = D.unpriced.filter(u => modNum(u.responses) || modNum(u.credits)); if (!xs.length) return "";
  return `<h3>${esc(t("Models not in the price table"))}</h3><p class="note">${esc(t("They have no API price (such as Kiro's own model choice, auto), so they aren't on the map or in the multiples."))}</p><ul class="mdun">${xs.map(u => `<li><span class="mono">${esc(u.model)}</span> <span class="muted">${esc([modNum(u.credits) ? cr(modNum(u.credits)) : "", modNum(u.responses) ? t("{r} responses", {r: commas(modNum(u.responses))}) : ""].filter(Boolean).join(" · "))}</span></li>`).join("")}</ul>`;
}
// modSay は、図の読み取り（1 文）と、同じ提供元で 1 つ下の位置のモデルなら何倍か
function modSay(D){
  if (!D.used.length) return say(t("No model use recorded in the last {n} days. The map shows the current lineup.", {n: D.days}));
  const n1 = D.main, pc = D.tot.cost > 0 && n1.a ? Math.round(n1.a.cost * 100 / D.tot.cost) : null;
  const top = D.list.filter(x => x.rank && x.rank <= MODEL_TOP), pcTop = D.tot.cost > 0 ? Math.round(top.reduce((s, x) => s + (x.a ? x.a.cost : 0), 0) * 100 / D.tot.cost) : null;
  const s = pc == null ? t("Last {n} days: you used {m} the most", {n: D.days, m: modName(n1.m.id)})
    : t("Last {n} days: {m} is {pc}% of estimated cost; the {k} you used most are {pk}%", {n: D.days, m: modName(n1.m.id), pc, k: top.length, pk: pcTop});
  const alt = D.list.filter(x => x.m.current && !modKind(x.m) && x.m.provider === n1.m.provider && x.m.class === n1.m.class - 1 && x.eff > 1e-6).sort((a, b) => b.eff - a.eff)[0];
  const then = alt && n1.eff > 0 ? t("The same token mix on {m} ({pos}, one position lower) would be {x} the price ({c} for these {n} days instead of {now})", {m: modName(alt.m.id), pos: MOD_CLASS()[alt.m.class], x: modX(alt.eff / n1.eff), c: usd(n1.a ? n1.a.cost * alt.eff / n1.eff : 0), n: D.days, now: usd(n1.a ? n1.a.cost : 0)}) : "";
  return say(s, then);
}
function modDraw(){
  const V = $("#modv"); if (!V) return;
  if (!modOn()){ V.hidden = true; return; }
  V.hidden = false;
  const D = modData(), pc = D.w.map(v => Math.round(v * 100));
  const when = D.from && D.to ? t("{from} – {to} (last {n} days)", {from: md(D.from), to: md(D.to), n: D.days}) : "";
  const mix = D.own ? t("Your mix: input {a}%, output {b}%, cache write {c}%, cache read {d}% of tokens in the last {n} days", {a: pc[0], b: pc[1], c: pc[2] + pc[3], d: pc[4], n: D.days})
    : t("No tokens in the last {n} days, so prices assume 3 input tokens for each output token", {n: D.days});
  V.innerHTML = `<div class="panel prpanel mdpanel"><div class="prhead"><div><h2 id="modh">${ico("ai")}${esc(t("Models"))}</h2><p class="prwhen">${esc(when)}</p></div></div>
    ${modSay(D)}${modMap(D)}
    <p class="note mdnote">${esc(t("Lineup position is where the model sits in its provider's lineup, from its family name and price. It is not a benchmark score: kiroku has no benchmark data (it isn't in your history, and kiroku doesn't fetch it). \"Good for\" and \"Less suited to\" are general guidance for that position."))}</p>
    <p class="ifxs">${fx(t("per 1M = Σ (share of your tokens × the model's price for that kind of token)"), "", mix)}${fx(t("vs main = the model's price per 1M ÷ your main model's"))}</p>
    ${modTable(D)}${modPerf(D)}${modUnpriced(D)}
    <p class="note">${esc(t("Prices are standard API rates from kiroku's price table (as of {d}); service tiers, long-context rates and subscriptions are not applied. Current models are the newest version of each family; older ones are shown only if you used them. Kiro credits are shown as recorded and are not converted. Context windows are known only for Claude models.", {d: (META.prices && META.prices.asOf) || "—"}))}</p></div>`;
}
// modSync は render が呼ぶ：表示の切り替えに「モデル」を出すかどうかと、開いていれば描き直し
function modSync(){ const b = $("#modtab"), on = modOn(); if (b) b.hidden = !on;
  if (st.view === "mod"){ if (on) modDraw(); else st.view = "cal"; } }

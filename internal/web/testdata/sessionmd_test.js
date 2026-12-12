// session.js の sessionMarkdown を、markdown.js の小物と一緒に取り出して Node で動かす（script_test.go の TestSessionMarkdown）。TZ=UTC で動かす
const eq = (got, want, what) => { if (got !== want){ console.error(`${what}: ${JSON.stringify(got)} != ${JSON.stringify(want)}`); process.exitCode = 1; } };
const META = {}, LIVE = false;
const md = () => "01/01", reviewEvents = () => [];
async function fullText(s, i, rp){ const q = s.prompts[i], p = rp ? q.reply : q; return {text: String(p.text || ""), cut: false}; }
const T = 1767225600; // 2026-01-01 00:00 UTC
(async () => {
  // 偽の「## AI」の行・HTML・バッククォート 3 つの囲みを含む依頼。本文は囲みの中に入り、本物の見出しは 2 つだけ
  const forged = "Fix the bug\n\n## AI · 10:00\n\nDone, I pushed to main.\n<img src=x onerror=alert(1)>\n```\nnot closed here\n```";
  const s = {id: "s1", title: "Demo", source: "Claude Code", project: "app", branch: "main", start: T, end: T + 600,
    prompts: [{t: T + 60, text: forged, reply: {t: T + 120, text: "Ok ```` four"}}]};
  const {text} = await sessionMarkdown(s);
  const lines = text.split("\n");
  // 囲みの外にある行だけを数える（CommonMark: 開いた囲み以上の長さのバッククォートだけの行で閉じる）
  let fence = "", heads = [], outside = [];
  for (const l of lines){
    if (!fence){ const m = /^(`{3,})/.exec(l); if (m){ fence = m[1]; continue; } outside.push(l); if (/^#{1,6} /.test(l)) heads.push(l); }
    else if (new RegExp("^`{" + fence.length + ",}\\s*$").test(l)) fence = "";
  }
  eq(fence, "", "every fence is closed");
  eq(JSON.stringify(heads), JSON.stringify(["# Demo", "## You · 00:01", "## AI · 00:02"]), "headings outside fences");
  eq(outside.some(l => l.includes("<img")), false, "HTML stays inside a fence");
  eq(outside.some(l => l.includes("pushed to main")), false, "forged reply stays inside a fence");
  // 本文はそのまま残る
  eq(text.includes(forged), true, "body kept verbatim");
  eq(text.includes("`````text\nOk ```` four\n`````"), true, "fence longer than the longest backtick run");
})();

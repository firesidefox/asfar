#!/usr/bin/env python3
"""生成本地售后检索评测报告。报告包含输入原文，请按原始资料的权限保管。"""

import argparse
import json
import os
from pathlib import Path
import secrets


def records(path, name):
    rows = {}
    with path.open("rb") as stream:
        for number, raw in enumerate(stream, 1):
            if not raw.strip():
                continue
            problem = f"{name}第 {number} 行"
            try:
                row = json.loads(raw.decode("utf-8-sig"))
            except (UnicodeError, json.JSONDecodeError):
                raise ValueError(problem + "不是有效的 UTF-8 JSON") from None
            key = row.get("case_id") if isinstance(row, dict) else None
            if not isinstance(key, str) or not key.strip() or key in rows:
                raise ValueError(problem + "的 case_id 缺失或重复")
            if name == "案例":
                ids = row.get("expected_document_ids", [])
                if not isinstance(ids, list) or any(not isinstance(i, str) or not i.strip() for i in ids):
                    raise ValueError(problem + "的 expected_document_ids 应为文档标识数组")
                if not all(isinstance(row.get(f), str) and row[f].strip() for f in ("question", "product_id")):
                    raise ValueError(problem + "缺少产品或问题")
                history = row.get("history", [])
                if not isinstance(history, list) or any(
                    not isinstance(msg, dict) or msg.get("role") not in ("user", "assistant")
                    or not isinstance(msg.get("text"), str) for msg in history
                ):
                    raise ValueError(problem + "的 history 应为包含角色和文本的前文数组")
                if (row.get("image_status", "none") not in ("none", "unavailable", "ocr")
                        or not isinstance(row.get("image_text", ""), str)):
                    raise ValueError(problem + "的截图状态或识别文本无效")
            else:
                for field in ("evidence", "baseline_evidence"):
                    if field == "baseline_evidence" and row.get(field) is None:
                        continue
                    evidence = row.get(field)
                    if not isinstance(evidence, list) or any(
                        not isinstance(e, dict) or not all(
                            isinstance(e.get(f, ""), str) for f in ("document_id", "title", "excerpt", "source_ref")
                        ) for e in evidence
                    ):
                        raise ValueError(problem + f"的 {field} 应为证据数组")
            rows[key] = row
    return rows


def compact(value):
    return json.dumps(value, ensure_ascii=False, separators=(",", ":"), allow_nan=False)


def generate(cases, results, out):
    original = records(cases, "案例")
    answers = records(results, "检索结果")
    if not original or original.keys() != answers.keys():
        raise ValueError("请提供非空案例和一一对应的结果。两份文件的 case_id 必须一致。")
    rows = []
    for key, case in original.items():
        result = answers[key]
        # Keep the immutable fields as serialized JSON. Browser number parsing
        # would lose precision on unknown 64-bit fields during re-export.
        labels = {k: case.pop(k) for k in ("expected_document_ids", "review_status") if k in case}
        rows.append({
            "base": compact(case), "labels": labels, "status": result.get("status", ""),
            "evidence": result["evidence"], "needs_review": result.get("needs_review", True),
            "baseline_evidence": result.get("baseline_evidence"),
        })
    # JSON sits in a non-executable script element. Escape end tags before
    # interpolation and only render user data through DOM textContent.
    payload = (compact(rows).replace("&", r"\u0026").replace("<", r"\u003c").replace(">", r"\u003e")
               .replace("\u2028", r"\u2028").replace("\u2029", r"\u2029"))
    page = HTML.replace("__NONCE__", secrets.token_hex(16)).replace("__ROWS__", payload)
    with open(out, "x", encoding="utf-8", opener=lambda p, flags: os.open(p, flags, 0o600)) as f:
        f.write(page)
    return len(rows)


def main():
    parser = argparse.ArgumentParser(description="离线核对历史群问答和本次检索结果")
    for flag, help_text in (("cases", "原始案例 JSONL"), ("results", "检索结果 JSONL"), ("out", "新建 HTML 文件")):
        parser.add_argument("--" + flag, required=True, type=Path, help=help_text)
    args = parser.parse_args()
    try:
        count = generate(args.cases, args.results, args.out)
    except FileExistsError:
        parser.error("输出文件已存在，请换用新路径")
    except OSError:
        parser.error("无法读写指定文件，请检查路径和权限")
    except ValueError as exc:
        parser.error(str(exc))
    print(f"已生成 {count} 条案例的本地评测报告。")


HTML = r"""<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; script-src 'nonce-__NONCE__'; style-src 'nonce-__NONCE__'; base-uri 'none'; form-action 'none'; connect-src 'none'">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>售后检索评测 · 逐条核对</title>
<style nonce="__NONCE__">
:root{--ink:#172c37;--muted:#506773;--line:#d7e0e2;--teal:#006b62;--pale:#e4f5f0;--warn:#8a4c13}
*{box-sizing:border-box}
body{margin:0;background:#f2f5f6;color:var(--ink);font:15px/1.6 -apple-system,BlinkMacSystemFont,"PingFang SC","Microsoft YaHei",sans-serif}
main{max-width:1530px;margin:auto;padding:25px clamp(14px,3vw,46px)}
header,.bar,.row,.actions,nav{display:flex;align-items:center;gap:10px;flex-wrap:wrap}
header,.row,nav{justify-content:space-between}
h1,h2,h3,p{margin:0}
h1{font-size:25px;letter-spacing:.02em}
h2{font-size:19px}
h3{font-size:14px;margin:17px 0 6px}
small,.meta,nav,#progress{color:var(--muted);font-size:13px}
.meta{overflow-wrap:anywhere}
button,input,select{font:inherit;border:1px solid #bacace;border-radius:7px;padding:7px 12px;color:var(--ink);background:white}
button,select,input[type=checkbox],label{cursor:pointer}
button:hover:not(:disabled){border-color:var(--teal);background:var(--pale);color:var(--teal)}
button:disabled{opacity:.48;cursor:default}
:focus-visible{outline:3px solid #299bca;outline-offset:2px}
.primary{background:var(--teal);border-color:var(--teal);color:white;font-weight:600}
.metrics{display:grid;grid-template-columns:repeat(4,1fr);margin:20px 0 8px;border:1px solid var(--line);border-radius:12px;background:white}
.metrics div{padding:12px 20px;color:var(--muted);font-size:13px}
.metrics b{display:block;margin-top:2px;font-size:26px;line-height:1.25;color:var(--ink);font-variant-numeric:tabular-nums}
#rate{color:var(--teal)}
.bar{margin:19px 0 12px;gap:8px}
#keyword{min-width:190px;flex:1}
.layout{display:grid;grid-template-columns:minmax(265px,30%) minmax(0,1fr);gap:16px;align-items:start}
aside,article{border:1px solid var(--line);border-radius:12px;overflow:hidden;background:white}
aside{position:sticky;top:12px}
nav{padding:12px 14px;border-bottom:1px solid var(--line)}
nav button{padding:3px 9px}
#cases{max-height:min(72vh,980px);overflow:auto}
.entry{display:block;border:0;border-radius:0;border-bottom:1px solid var(--line);padding:13px 15px;text-align:left;width:100%}
.entry[aria-current=true]{background:var(--pale);box-shadow:inset 4px 0 var(--teal)}
.entry:last-child{border-bottom:0}
.entry strong{display:-webkit-box;-webkit-line-clamp:2;-webkit-box-orient:vertical;overflow:hidden;overflow-wrap:anywhere;margin:5px 0;font-size:14px}
.good{color:var(--teal)}
.warn{color:var(--warn)}
article{padding:20px clamp(14px,2vw,30px)}
.text{white-space:pre-wrap;overflow-wrap:anywhere;line-height:1.75;max-height:36vh;overflow:auto}
.conversation{border-left:3px solid #c3d8d5;padding-left:12px;margin:10px 0}
.conversation p{margin-bottom:8px}
#paired{font-size:14px;color:var(--teal);margin:6px 0}
#question{margin:9px 0}
.compare{display:grid;grid-template-columns:minmax(0,2fr) minmax(0,3fr);gap:20px}
.ref,.hit{border-radius:8px;padding:13px;margin:7px 0 12px}
.ref{background:#f3f6f7}
.ref .text,.hit .text{margin-top:8px}
.hit{border:1px solid var(--line)}
.hit:has(:checked){border-color:var(--teal);background:#f6fcf9}
label{display:flex;gap:8px;align-items:flex-start;font-weight:600;overflow-wrap:anywhere}
input[type=checkbox]{accent-color:var(--teal);width:17px;height:17px;flex:none;margin:4px 0}
.actions{border-top:1px solid var(--line);padding-top:16px;margin-top:16px}
.actions small{flex:1;min-width:170px}
#empty{padding:50px 10px;text-align:center;color:var(--muted)}
footer{margin:12px 0;color:var(--muted);font-size:13px}
@media(max-width:930px){.compare{grid-template-columns:1fr;gap:4px}}
@media(max-width:700px){main{padding:14px}.metrics{grid-template-columns:1fr 1fr}.metrics div{padding:9px 13px}.metrics b{font-size:22px}.layout{grid-template-columns:1fr}aside{position:static}#cases{max-height:28vh}.bar>*{flex:auto}#keyword{width:100%}}
</style>
</head>
<body>
<main>
<header>
<div><h1>售后检索评测</h1><small>群问答逐条核对 · 离线报告</small></div>
<div class="row"><span id="progress" role="status"></span><button class="primary" id="export">导出全部标注 JSONL</button></div>
</header>
<div class="metrics">
<div>全部案例<b id="total"></b></div><div>检索到证据<b id="covered"></b></div>
<div>检索覆盖率<b id="rate"></b></div><div>人工已核对<b id="reviewed"></b></div>
</div>
<p id="paired"></p>
<small>仅对照检索结果，不评估模型回答或图片理解。覆盖率按返回至少一条证据的案例占比计算，不能代表回答准确率。机器人旧答未经人工核对前不能作为标准答案。</small>
<div class="bar">
<input id="keyword" type="search" placeholder="搜索问题、前文、OCR、参考答或证据" aria-label="关键词" autocomplete="off" spellcheck="false">
<select id="evidence" aria-label="检索证据"><option value="">全部证据状态</option><option value="yes">有证据</option><option value="no">无证据</option></select>
<select id="origin" aria-label="参考答来源"><option value="">全部来源</option><option value="robot">机器人旧答</option><option value="human">人工回复</option><option value="self">提问人自述</option></select>
<select id="turns" aria-label="对话轮次"><option value="">全部轮次</option><option value="multi">有多轮前文</option><option value="single">仅当前问题</option></select>
<select id="image" aria-label="截图依赖"><option value="">全部截图状态</option><option value="has">涉及截图</option><option value="unavailable">截图缺失</option><option value="ocr">有脱敏 OCR</option><option value="none">无截图</option></select>
<select id="month" aria-label="月份"><option value="">全部月份</option></select>
<select id="review" aria-label="核对状态"><option value="">全部核对状态</option><option value="pending">待核对</option><option value="reviewed">已核对</option></select>
<button id="reset">重置筛选</button>
</div>
<div class="layout">
<aside>
<nav><b id="count"></b><div><button id="prev">上一条</button> <button id="next">下一条</button></div></nav>
<div id="cases"></div>
</aside>
<article>
<div id="empty" hidden>当前筛选下没有案例，请调整条件。</div>
<section id="detail">
<div class="row"><span class="meta" id="heading"></span><b id="state"></b></div>
<div id="history" class="conversation text"></div>
<div id="imageInfo" class="text"></div>
<h3>本轮问题</h3>
<h2 id="question" class="text"></h2>
<div class="compare">
<section><h3>群历史参考答</h3><div class="ref"><b id="by"></b><p class="text" id="answer"></p></div>
<p class="meta">先判断原问题需要什么证据，再核对本次检索。旧回复可能有遗漏或错误。</p>
<div id="prior"></div>
<h3>单句对照 · 仅用本轮问题</h3>
<div id="baseline"></div></section>
<section><h3 id="found"></h3><p class="meta">勾选能支持回答的文档。相同文档的多个片段同步勾选。</p><div id="matches"></div></section>
</div>
<div class="actions"><small id="decision"></small><button id="undo">退回待核对</button><button id="confirm" class="primary"></button></div>
</section>
</article>
</div>
<footer>仅在当前页面保存修改。离开前请导出，导出包含全部案例及原始字段。未标注预期文档的案例不参与文档命中率计算。报告与导出文件都包含原文，请妥善保管。</footer>
</main>
<script type="application/json" id="payload">__ROWS__</script>
<script nonce="__NONCE__">
"use strict";
const $ = id => document.getElementById(id);
const rows = JSON.parse($("payload").textContent);
const origin = row => row.data.self_reported ? "提问人自述" : ({robot:"机器人旧答",human:"人工回复"})[row.data.source_type] || "来源未注明";
const imageLabel = row => ({ocr:"脱敏 OCR",unavailable:"截图缺失",none:"无截图"})[row.image];
const expected = row => row.labels.expected_document_ids || [];
const reviewed = row => row.labels.review_status
  ? ["reviewed","approved"].includes(row.labels.review_status) : !row.needs_review;
const hit = row => row.evidence.some(e=>e.document_id && expected(row).includes(e.document_id));
const state = row => !reviewed(row) ? "待核对" : !row.labels.expected_document_ids
  ? "已核对 · 未标文档" : hit(row) ? "已核对 · 命中" : "已核对 · 未命中";

function element(tag, className, text) {
  const el = document.createElement(tag);
  el.className = className;
  if (text !== undefined) el.textContent = text;
  return el;
}
for (const r of rows) {
  const d = r.data = JSON.parse(r.base);
  r.history = d.history || [];
  r.image = d.image_status || "none";
  r.month = String(d.date || "").slice(0,7);
  r.search = [d.case_id,d.product_id,d.version,d.question,d.reference_answer,d.image_text,
    ...r.history.map(m=>m.text), ...r.evidence.concat(r.baseline_evidence || [])
      .flatMap(e=>[e.title,e.excerpt,e.document_id,e.source_ref])].join("\n").toLowerCase();
}
for (const month of [...new Set(rows.map(r=>r.month).filter(Boolean))].sort().reverse()) {
  $("month").add(new Option(month, month));
}
const covered = rows.filter(r=>r.evidence.length).length;
$("total").textContent = rows.length;
$("covered").textContent = covered;
$("rate").textContent = (covered / rows.length * 100).toFixed(1) + "%";
const paired = rows.filter(r=>Array.isArray(r.baseline_evidence));
if (paired.length) {
  const current = paired.filter(r=>r.evidence.length).length;
  const single = paired.filter(r=>r.baseline_evidence.length).length;
  $("paired").textContent = "在有单句对照的 "+paired.length+" 条案例中，本次检索有 "+current+" 条返回证据，仅用本轮问题有 "+single+" 条返回证据。";
}

let active = rows[0], visible = rows, dirty = false;
const filters = ["keyword","evidence","origin","month","review","turns","image"];
function filter() {
  const [key,ev,by,month,rev,turns,image] = filters.map(id=>$(id).value);
  const term = key.trim().toLowerCase();
  return rows.filter(r=>(!term || r.search.includes(term))
    && (!ev || (ev==="yes")===!!r.evidence.length)
    && (!by || (by==="self" ? r.data.self_reported : by===r.data.source_type)) && (!month || month===r.month)
    && (!turns || (turns==="multi")===!!r.history.length)
    && (!image || (image==="has" ? r.image!=="none" : r.image===image))
    && (!rev || (rev==="reviewed")===reviewed(r)));
}
function selectDocument(row, id, text) {
  const label = element("label","");
  const box = document.createElement("input");
  box.type = "checkbox";
  box.disabled = !id;
  box.checked = !!id && expected(row).includes(id);
  box.onchange = () => {
    const ids = new Set(expected(row));
    if (box.checked) ids.add(id); else ids.delete(id);
    row.labels.expected_document_ids = [...ids];
    update("pending");
  };
  label.append(box, element("span","",text));
  return label;
}
function detail(r) {
  const d = r.data;
  $("heading").textContent = [d.product_id,d.version,d.date,d.case_id].filter(Boolean).join("  ·  ");
  $("state").textContent = state(r);
  $("state").className = reviewed(r) ? "good" : "warn";
  const history = $("history");
  history.hidden = !r.history.length;
  history.replaceChildren();
  if (r.history.length) history.append(element("b","meta","多轮前文 · "+r.history.length+" 条"));
  for (const message of r.history) {
    history.append(element("strong",message.role==="user"?"good":"meta",message.role==="user"?"提问人":"历史回复"),
      element("p","",message.text));
  }
  const info = $("imageInfo");
  info.replaceChildren(element("b",r.image==="unavailable"?"warn":"meta",imageLabel(r)));
  if (r.image==="unavailable") info.append(element("span","warn"," · 缺少原图，请谨慎判断上下文是否充分。"));
  if (r.image==="ocr") info.append(element("p","",d.image_text||"未提供可用的识别文本"));
  $("question").textContent = d.question;
  $("by").textContent = origin(r) + (d.source_type==="robot" && !reviewed(r) ? " · 未经人工核对" : "");
  $("by").className = d.source_type==="robot" ? "warn" : "good";
  $("answer").textContent = d.reference_answer || "未记录参考答";
  $("prior").replaceChildren();
  const missed = expected(r).filter(id=>!r.evidence.some(e=>e.document_id===id));
  if (missed.length) {
    $("prior").append(element("h3","warn","本次未召回的预期文档"));
    for (const id of missed) $("prior").append(selectDocument(r,id,id));
    $("prior").append(element("small","","保留勾选可用于复评未命中的文档。"));
  }
  $("found").textContent = "本次检索证据 · " + r.evidence.length + " 条";
  const baseline = $("baseline");
  baseline.replaceChildren();
  if (!r.baseline_evidence?.length) {
    baseline.append(element("p","meta",r.baseline_evidence ? "单句检索未返回证据" : "未提供单句对照结果"));
  }
  for (const [index,e] of (r.baseline_evidence || []).entries()) {
    const block = element("div","ref");
    block.append(element("strong","meta",(index+1)+" · "+(e.title||"未命名文档")),
      element("p","text",e.excerpt||"无摘录"),
      element("div","meta",[e.document_id,e.source_ref].filter(Boolean).join(" · ")));
    baseline.append(block);
  }
  const list = $("matches");
  list.replaceChildren();
  if (!r.evidence.length) list.append(element("p","ref warn","未返回证据，请核对是否缺少适用资料。"));
  r.evidence.forEach((e,index)=>{
    const block = element("div","hit");
    block.append(selectDocument(r,e.document_id,(index+1)+" · "+(e.title||"未命名文档")),
      element("p","text",e.excerpt||"无摘录"),
      element("div","meta",[e.document_id||"缺少文档 ID，无法勾选",e.source_ref].filter(Boolean).join(" · ")));
    list.append(block);
  });
  $("decision").textContent = "已选 " + expected(r).length + " 份预期文档" + (r.status ? " · 检索状态 " + r.status : "");
  $("confirm").textContent = hit(r) ? "确认命中" : "确认未命中";
  $("undo").disabled = !reviewed(r);
}
function render(prefer=active) {
  const previous = visible.indexOf(active);
  visible = filter();
  const pos = visible.includes(prefer) ? visible.indexOf(prefer) : Math.min(Math.max(0,previous), visible.length-1);
  active = visible[pos];
  $("reviewed").textContent = rows.filter(reviewed).length+" / "+rows.length;
  $("count").textContent = (pos+1)+" / "+visible.length+" 条";
  $("prev").disabled = pos<=0;
  $("next").disabled = pos>=visible.length-1;
  $("detail").hidden = !active;
  $("empty").hidden = !!active;
  const list = $("cases");
  list.replaceChildren();
  visible.forEach((r,i)=>{
    const button = element("button","entry");
    button.setAttribute("aria-current",String(i===pos));
    button.append(element("small","",[r.data.date,r.data.product_id,origin(r)].filter(Boolean).join(" · ")),
      element("strong","",r.data.question),
      element("div","meta",(r.history.length ? r.history.length+" 条前文" : "单轮")+" · "+imageLabel(r)),
      element("small",reviewed(r)?"good":"warn",state(r)+" · "+(r.evidence.length ? r.evidence.length+" 条证据" : "无证据")));
    button.onclick = ()=>render(r);
    list.append(button);
  });
  if (active) {
    detail(active);
    list.children[pos].scrollIntoView({block:"nearest"});
  }
}
function update(status) {
  active.labels.review_status = status;
  dirty = true;
  $("progress").textContent = "有未导出的修改";
  render();
}
$("prev").onclick = ()=>render(visible[visible.indexOf(active)-1]);
$("next").onclick = ()=>render(visible[visible.indexOf(active)+1]);
$("confirm").onclick = ()=>{
  active.labels.expected_document_ids = [...new Set(expected(active))];
  update("reviewed");
};
$("undo").onclick = ()=>update("pending");
for (const id of filters) $(id).oninput = ()=>render(filter()[0]);
$("reset").onclick = ()=>{
  for (const id of filters) $(id).value = "";
  render(rows[0]);
};
function jsonl() {
  return rows.map(r=>Object.keys(r.labels).length
    ? r.base.slice(0,-1)+","+JSON.stringify(r.labels).slice(1) : r.base).join("\n")+"\n";
}
$("export").onclick = ()=>{
  const url = URL.createObjectURL(new Blob([jsonl()],{type:"application/x-ndjson;charset=utf-8"}));
  const link = document.createElement("a");
  link.href = url;
  link.download = "aftersales-reviewed-"+new Date().toISOString().slice(0,10)+".jsonl";
  link.click();
  setTimeout(()=>URL.revokeObjectURL(url),30000);
  dirty = false;
  $("progress").textContent = "已请求导出 "+rows.length+" 条，请检查下载文件";
};
window.addEventListener("beforeunload",e=>{
  if (dirty) { e.preventDefault(); e.returnValue = true; }
});
render();
</script>
</body>
</html>
"""


if __name__ == "__main__":
    main()

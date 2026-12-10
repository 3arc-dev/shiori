import type { AgentEvent, Thread } from "./types.ts";

export interface OrganizedTurn {
  visible: AgentEvent[];
  thought: string | null;
  usage: { used: number; size?: number } | null;
  otherRaw: string[];
}

export function organizeTurnEvents(events: AgentEvent[]): OrganizedTurn {
  const visible: AgentEvent[] = [];
  const thoughts: string[] = [];
  const otherRaw: string[] = [];
  let usage: { used: number; size?: number } | null = null;
  for (const event of events) {
    if (event.type === "thought") {
      if (event.text) thoughts.push(event.text);
      continue;
    }
    if (event.type === "usage") {
      usage = { used: event.used, size: event.size };
      continue;
    }
    if (event.type === "raw") {
      let parsed: Record<string, unknown> | null = null;
      try {
        const value: unknown = JSON.parse(event.line);
        if (value && typeof value === "object" && !Array.isArray(value)) {
          parsed = value as Record<string, unknown>;
        }
      } catch {}
      if (parsed && typeof parsed.sessionUpdate === "string") {
        if (parsed.sessionUpdate === "agent_thought_chunk") {
          const content =
            parsed.content && typeof parsed.content === "object" && !Array.isArray(parsed.content)
              ? (parsed.content as Record<string, unknown>)
              : null;
          if (content && content.type === "text" && typeof content.text === "string") {
            thoughts.push(content.text);
          }
          continue;
        }
        if (parsed.sessionUpdate === "usage_update") {
          if (typeof parsed.used === "number") {
            usage = {
              used: parsed.used,
              size: typeof parsed.size === "number" ? parsed.size : undefined,
            };
          }
          continue;
        }
        if (
          parsed.sessionUpdate === "available_commands_update" ||
          parsed.sessionUpdate === "session_info_update"
        ) {
          continue;
        }
      }
      otherRaw.push(event.line);
      continue;
    }
    visible.push(event);
  }
  return {
    visible,
    thought: thoughts.length ? thoughts.join("") : null,
    usage,
    otherRaw,
  };
}

export interface EditorSnapshot {
  prompt: string;
  provider: string;
  model: string;
  cwd: string;
}

export function editorDirty(snapshot: EditorSnapshot | null, thread: Thread): boolean {
  if (!snapshot) return false;
  const draft = thread.draft ?? { prompt: "", provider: thread.provider, model: thread.model };
  const editable = thread.turns.length === 0;
  return (
    snapshot.prompt !== draft.prompt ||
    snapshot.model !== (draft.model ?? "") ||
    (editable && (snapshot.provider !== draft.provider || snapshot.cwd !== thread.cwd))
  );
}

function uiHead(token: string, archiveRetentionDays: number): string {
  return `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="shiori-token" content="${token.replace(/&/g, "&amp;").replace(/"/g, "&quot;").replace(/</g, "&lt;")}">
<title>shiori</title>
<style>
:root{color-scheme:light dark;--bg:#f6f7f9;--panel:#fff;--line:#d9dde3;--text:#20242a;--muted:#68707d;--accent:#245ed1;--danger:#b3261e;--warn:#8a5700}
*{box-sizing:border-box}body{margin:0;font:14px/1.55 system-ui,-apple-system,sans-serif;background:var(--bg);color:var(--text)}
button,input,select,textarea{font:inherit}button{cursor:pointer;border:1px solid var(--line);border-radius:6px;background:var(--panel);color:var(--text);padding:6px 12px}button:hover{border-color:var(--accent)}button.primary{background:var(--accent);border-color:var(--accent);color:#fff}button.danger{color:var(--danger)}button:disabled{opacity:.45;cursor:not-allowed}
header{height:54px;display:flex;align-items:center;gap:12px;padding:0 18px;border-bottom:1px solid var(--line);background:var(--panel)}header h1{font-size:18px;margin:0}header .rule{color:var(--muted);font-size:12px}header button{margin-left:auto}
.layout{display:grid;grid-template-columns:300px minmax(0,1fr);height:calc(100vh - 54px)}aside{border-right:1px solid var(--line);overflow:auto;background:var(--panel)}.project{padding:14px 12px 4px}.project h2{font-size:12px;color:var(--muted);margin:0 6px 8px;overflow-wrap:anywhere}.thread-button{display:block;width:100%;text-align:left;border:0;border-radius:7px;padding:9px;background:transparent}.thread-button:hover,.thread-button.selected{background:color-mix(in srgb,var(--accent) 10%,transparent)}.thread-title{font-weight:600;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}.thread-meta{display:flex;align-items:center;gap:6px;color:var(--muted);font-size:11px;margin-top:3px}.empty{padding:24px;color:var(--muted)}
main{overflow:auto;padding:22px}.detail{max-width:920px;margin:auto}.detail-head{display:flex;align-items:start;gap:12px;margin-bottom:16px}.detail-head h2{margin:0;overflow-wrap:anywhere}.meta{color:var(--muted);font-size:12px;overflow-wrap:anywhere}.actions{display:flex;gap:8px;margin-left:auto;flex-wrap:wrap}
.badge{display:inline-block;border-radius:999px;padding:1px 8px;font-size:11px;background:#e7ebf0;color:#39414d}.badge.running{background:#dbe8ff;color:#174ea6}.badge.waiting_permission{background:#fff0c2;color:var(--warn)}.badge.error{background:#fde2e0;color:var(--danger)}.badge.idle{background:#dff3e4;color:#216e39}.badge.stopped{background:#eceff2;color:#59616d}
.turn{border:1px solid var(--line);border-radius:9px;background:var(--panel);margin:0 0 16px;overflow:hidden}.turn-head{padding:10px 14px;border-bottom:1px solid var(--line);background:color-mix(in srgb,var(--line) 25%,transparent)}.turn-head strong{display:block;white-space:pre-wrap;overflow-wrap:anywhere}.event{padding:10px 14px;border-top:1px solid var(--line)}pre{margin:0;white-space:pre-wrap;overflow-wrap:anywhere;font:13px/1.55 ui-monospace,SFMono-Regular,Menlo,monospace}.tool summary{cursor:pointer;color:var(--accent);font-weight:600}.tool .io{margin-top:8px;color:var(--muted)}.thought summary,.raw summary{cursor:pointer;color:var(--muted);font-weight:600}.thought pre{margin-top:8px;color:var(--muted)}.error{color:var(--danger);white-space:pre-wrap}.raw{color:var(--muted)}.raw pre{margin-top:8px}
.permission{border:2px solid #d99a00;border-radius:9px;padding:14px;margin:12px 0;background:color-mix(in srgb,#fff0c2 65%,var(--panel))}.permission h3{margin:0 0 8px}.permission .options{display:flex;gap:8px;flex-wrap:wrap}.permission .decided{color:var(--muted)}
.auto-approved{color:var(--muted);font-size:12px}.perm-bar{display:flex;align-items:center;gap:8px;margin-top:8px;font-size:12px;color:var(--muted)}.perm-bar select{width:auto;padding:4px 8px;font-size:12px}.warn-banner{border:1px solid var(--danger);border-radius:8px;padding:10px 12px;margin:0 0 14px;background:color-mix(in srgb,var(--danger) 10%,var(--panel));color:var(--danger);font-size:13px}
.editor{border:1px solid var(--line);border-radius:9px;background:var(--panel);padding:14px;margin-top:18px}.editor h3{margin:0 0 10px}.fields{display:grid;grid-template-columns:140px 1fr;gap:8px 12px;margin-bottom:10px}.fields label{display:flex;flex-direction:column;gap:4px}.fields .wide{grid-column:1/-1}input,select,textarea{width:100%;border:1px solid var(--line);border-radius:6px;background:var(--bg);color:var(--text);padding:7px}textarea{min-height:120px;resize:vertical}.editor-foot{display:flex;align-items:center;gap:10px;margin-top:10px}.save-state{color:var(--muted);font-size:12px}.editor-foot button:last-child{margin-left:auto}
@media(max-width:760px){.layout{grid-template-columns:1fr;height:auto}aside{border-right:0;border-bottom:1px solid var(--line);max-height:35vh}main{padding:14px}.fields{grid-template-columns:1fr}.detail-head{flex-direction:column}.actions{margin-left:0}}
@media(prefers-color-scheme:dark){:root{--bg:#15181d;--panel:#1d2127;--line:#363c45;--text:#e7e9ed;--muted:#9aa3af;--accent:#7aa7ff;--danger:#ff9d95;--warn:#f0c56a}.badge{background:#333a45;color:#d8dee7}.badge.running{background:#203b68;color:#b6d2ff}.badge.waiting_permission{background:#574514;color:#ffe3a1}.badge.error{background:#5b2724;color:#ffc0ba}.badge.idle{background:#21432d;color:#b9e8c7}button.primary{color:#101725}.permission{background:#3b321d}}
</style>
</head>
<body>
<header><h1>shiori</h1><span class="rule">Choose Send to run agy</span><span class="rule">Archived threads are deleted after ${archiveRetentionDays} days</span><button id="new-draft">New Draft</button></header>
<div class="layout"><aside id="sidebar"><div class="empty">Loading drafts…</div></aside><main id="main"><div class="empty">Select a thread in the sidebar</div></main></div>
`;
}

export function renderAppScript(): string {
  return `"use strict";
const token=document.querySelector('meta[name="shiori-token"]').content;
const editorDirty=${editorDirty.toString()};
const organizeTurnEvents=${organizeTurnEvents.toString()};
const labels={draft:"Draft",running:"Running",idle:"Idle",error:"Error",stopped:"Stop",waiting_permission:"Waiting for permission"};
const permLabels={ask:"Ask every time",read_only:"Auto-approve read-only actions",allow_all:"Auto-approve in sandbox"};
const state={threads:[],selected:null,stream:null,saveTimer:null};
const sidebar=document.getElementById("sidebar");
const main=document.getElementById("main");
function el(tag,className,text){const node=document.createElement(tag);if(className)node.className=className;if(text!==undefined)node.textContent=text;return node}
async function api(path,options={}){const headers={};if(options.method&&options.method!=="GET")headers["X-Shiori-Token"]=token;if(options.body!==undefined)headers["Content-Type"]="application/json";const response=await fetch(path,{...options,headers});if(!response.ok){let message=response.statusText;try{message=(await response.json()).error||message}catch{}throw new Error(message)}return response.status===204?null:response.json()}
function currentId(){const match=location.hash.match(/^#\\/thread\\/([^/]+)$/);return match?decodeURIComponent(match[1]):null}
async function loadList(){try{state.threads=await api("/api/threads");renderList()}catch(error){sidebar.replaceChildren(el("div","empty",\`Could not load threads: \${error.message}\`))}}
function renderList(){sidebar.replaceChildren();if(!state.threads.length){sidebar.append(el("div","empty","No drafts"));return}const groups=new Map();for(const thread of state.threads){if(!groups.has(thread.cwd))groups.set(thread.cwd,[]);groups.get(thread.cwd).push(thread)}for(const [cwd,threads] of groups){const group=el("section","project");group.append(el("h2",null,cwd));for(const thread of threads){const button=el("button","thread-button"+(thread.id===state.selected?.id?" selected":""));button.append(el("div","thread-title",thread.title));const meta=el("div","thread-meta");meta.append(el("span",\`badge \${thread.status}\`,labels[thread.status]||thread.status),el("span",null,thread.provider));button.append(meta);button.onclick=()=>{location.hash=\`#/thread/\${encodeURIComponent(thread.id)}\`};group.append(button)}sidebar.append(group)}}
function closeStream(){if(state.stream){state.stream.close();state.stream=null}}
async function openThread(id){closeStream();try{state.selected=await api(\`/api/threads/\${encodeURIComponent(id)}\`);renderList();renderDetail(true);state.stream=new EventSource(\`/api/threads/\${encodeURIComponent(id)}/events\`);state.stream.onmessage=(message)=>{try{const thread=JSON.parse(message.data);if(thread.id!==state.selected?.id)return;state.selected=thread;renderList();renderDetail(false)}catch{}}}catch(error){main.replaceChildren(el("div","error",error.message))}}
function statusBadge(status){return el("span",\`badge \${status}\`,labels[status]||status)}
function renderLive(thread){const live=el("div","detail-live");const head=el("div","detail-head");const heading=el("div");heading.append(el("h2",null,thread.title),statusBadge(thread.status));const meta=el("div","meta",\`\${thread.provider}\${thread.model?" / "+thread.model:""} · \${thread.cwd}\`);heading.append(meta);const permBar=el("label","perm-bar","Permission Mode");const permSelect=el("select");for(const mode of ["ask","read_only","allow_all"])permSelect.append(new Option(permLabels[mode],mode));permSelect.value=thread.permissionMode||"read_only";permSelect.disabled=thread.status==="running"||thread.status==="waiting_permission";permSelect.onchange=()=>action(()=>api(\`/api/threads/\${thread.id}/permission-mode\`,{method:"PUT",body:JSON.stringify({permissionMode:permSelect.value})}),"Permission mode updated");permBar.append(permSelect);heading.append(permBar);head.append(heading);const actions=el("div","actions");if(thread.status==="running"||thread.status==="waiting_permission"){const stop=el("button","danger","Stop");stop.onclick=()=>action(()=>api(\`/api/threads/\${thread.id}/stop\`,{method:"POST"}),"Stopped");actions.append(stop)}const remove=el("button","danger","Delete");remove.onclick=()=>{if(confirm("Delete this thread?"))action(()=>api(\`/api/threads/\${thread.id}\`,{method:"DELETE"}),"Deleted",true)};actions.append(remove);head.append(actions);live.append(head);if((thread.permissionMode||"read_only")==="allow_all"){live.append(el("div","warn-banner","Auto-approve in sandbox is enabled. agy starts with --sandbox --dangerously-skip-permissions and can run commands or access files in the workspace without asking."))}
for(const turn of thread.turns){const article=el("article","turn");const organized=organizeTurnEvents(turn.events);const turnHead=el("div","turn-head");const usageText=organized.usage?(\` · Usage \${organized.usage.used.toLocaleString()}\`+(organized.usage.size?\`/\${organized.usage.size.toLocaleString()} (\${Math.round(organized.usage.used/organized.usage.size*100)}%)\`:"")):"";turnHead.append(el("strong",null,turn.prompt),el("div","meta",\`\${new Date(turn.sentAt).toLocaleString()} · \${turn.status}\${usageText}\`));article.append(turnHead);if(organized.thought){const thought=el("details","event thought");thought.append(el("summary",null,"Thinking"),el("pre",null,organized.thought));article.append(thought)}for(const event of organized.visible)article.append(renderEvent(event,thread.id));if(organized.otherRaw.length){const other=el("details","event raw");other.append(el("summary",null,\`Other output (\${organized.otherRaw.length})\`),el("pre",null,organized.otherRaw.join("\\n")));article.append(other)}live.append(article)}
return live}
function renderDetail(forceEditor=false){const thread=state.selected;if(!thread)return;const existing=main.querySelector("section.detail");const existingLive=existing?.querySelector(".detail-live");const existingEditor=existing?.querySelector(".editor");if(!forceEditor&&existing&&existingLive&&existingEditor&&existing.dataset.threadId===thread.id&&existing.dataset.turnCount===String(thread.turns.length)){existingLive.replaceWith(renderLive(thread));const prompt=existingEditor.querySelector("textarea");const send=existingEditor.querySelector("button.primary");if(send&&prompt){send.disabled=thread.status==="running"||thread.status==="waiting_permission"||!prompt.value.trim()}return}main.replaceChildren();const detail=el("section","detail");detail.dataset.threadId=thread.id;detail.dataset.turnCount=String(thread.turns.length);detail.append(renderLive(thread),renderEditor(thread));main.append(detail)}
function renderEvent(event,threadId){if(event.type==="text")return el("pre","event",event.text);if(event.type==="error")return el("div","event error",event.message);if(event.type==="status")return el("div","event meta",\`Status: \${labels[event.status]||event.status}\`);if(event.type==="raw"){const details=el("details","event raw");details.append(el("summary",null,"Unparsed output"));details.append(el("pre",null,event.line));return details}if(event.type==="tool"){const details=el("details","event tool");details.append(el("summary",null,\`\${event.name} [\${event.status}]\`));if(event.input!=null){const input=el("div","io");input.append(el("div",null,"Input"),el("pre",null,format(event.input)));details.append(input)}if(event.output!=null){const output=el("div","io");output.append(el("div",null,"Output"),el("pre",null,format(event.output)));details.append(output)}return details}if(event.type==="permission"){if(event.autoApproved){const reason=event.autoApprovedReason==="allowed_list"?"Allowlist":"Read-only";return el("div","event auto-approved",\`Auto-approved (\${reason}): \${event.title}\`)}const card=el("section","permission");card.append(el("h3",null,event.title));if(event.decision){card.append(el("div","decided",\`Answered: \${event.decision}\`))}else{const options=el("div","options");for(const option of event.options){const button=el("button",null,option.name);button.onclick=()=>action(()=>api(\`/api/threads/\${threadId}/permission\`,{method:"POST",body:JSON.stringify({requestId:event.requestId,outcome:{outcome:"selected",optionId:option.optionId}})}),"Permission response sent");options.append(button)}card.append(options)}return card}return el("div","event raw",String(event))}
function format(value){return typeof value==="string"?value:JSON.stringify(value,null,2)}
function renderEditor(thread){const editor=el("section","editor");editor.append(el("h3",null,thread.turns.length?"Follow-up":"Draft"));const draft=thread.draft||{prompt:"",provider:thread.provider,model:thread.model};const fields=el("div","fields");const editable=thread.turns.length===0;const provider=el("label",null,"Provider");const providerSelect=el("select");for(const value of ["codex","pi","agy"]){const opt=new Option(value==="agy"?"agy (disabled)":value,value);if(value==="agy")opt.disabled=true;providerSelect.append(opt)}providerSelect.value=draft.provider;providerSelect.disabled=!editable;provider.append(providerSelect);fields.append(provider);const model=el("label",null,"Model (optional)");const modelInput=el("input");modelInput.value=draft.model||"";modelInput.placeholder="Unspecified";model.append(modelInput);fields.append(model);const cwd=el("label","wide","Working Directory");const cwdInput=el("input");cwdInput.value=thread.cwd;cwdInput.disabled=!editable;cwd.append(cwdInput);fields.append(cwd);editor.append(fields);const prompt=el("textarea");prompt.placeholder="Type a prompt to save it as a draft";prompt.value=draft.prompt;prompt.setAttribute("aria-label","Prompt");editor.append(prompt);const foot=el("div","editor-foot");const saveState=el("span","save-state","Saved");const send=el("button","primary","Send");const updateSendDisabled=()=>{const current=state.selected||thread;send.disabled=current.status==="running"||current.status==="waiting_permission"||!prompt.value.trim()||(editable?providerSelect.value:thread.provider)==="agy"};updateSendDisabled();const cancelSave=()=>{if(state.saveTimer){clearTimeout(state.saveTimer);state.saveTimer=null}};const buildBody=()=>{const body={draft:{prompt:prompt.value,provider:editable?providerSelect.value:thread.provider,model:modelInput.value.trim()||null}};if(editable)body.cwd=cwdInput.value.trim()||thread.cwd;return body};const scheduleSave=()=>{saveState.textContent="Unsaved…";updateSendDisabled();cancelSave();state.saveTimer=setTimeout(async()=>{try{const updated=await api(\`/api/threads/\${thread.id}/draft\`,{method:"PUT",body:JSON.stringify(buildBody())});state.selected=updated;saveState.textContent="Saved";updateSendDisabled();loadList()}catch(error){saveState.textContent=\`Could not save: \${error.message}\`;updateSendDisabled()}},400)};prompt.oninput=scheduleSave;modelInput.oninput=scheduleSave;if(editable){providerSelect.onchange=scheduleSave;cwdInput.oninput=scheduleSave}send.onclick=async()=>{cancelSave();send.disabled=true;try{await api(\`/api/threads/\${thread.id}/draft\`,{method:"PUT",body:JSON.stringify(buildBody())});await api(\`/api/threads/\${thread.id}/send\`,{method:"POST"});await openThread(thread.id)}catch(error){alert(error.message);updateSendDisabled()}};foot.append(saveState,send);editor.append(foot);return editor}
function readEditor(){const prompt=document.querySelector(".editor textarea");const selects=document.querySelectorAll(".editor select");const inputs=document.querySelectorAll(".editor input");return{prompt:prompt?.value||"",provider:selects[0]?.value||"codex",model:inputs[0]?.value||"",cwd:inputs[1]?.value||""}}
async function action(work,message,reloadList=false){try{await work();if(reloadList){closeStream();state.selected=null;location.hash="";await loadList();main.replaceChildren(el("div","empty","Select a thread in the sidebar"))}else await openThread(state.selected.id);if(message)console.info(message)}catch(error){alert(error.message)}}
async function route(){const id=currentId();if(id)await openThread(id);else{closeStream();state.selected=null;renderList();main.replaceChildren(el("div","empty","Select a thread in the sidebar"))}}
document.getElementById("new-draft").onclick=async()=>{try{const thread=await api("/api/drafts",{method:"POST",body:JSON.stringify({provider:"codex",model:null,cwd:"",prompt:""})});await loadList();location.hash=\`#/thread/\${encodeURIComponent(thread.id)}\`}catch(error){alert(error.message)}};
window.addEventListener("hashchange",route);setInterval(loadList,2000);route();loadList();
`;
}

export function renderUi(token: string, archiveRetentionDays: number): string {
  return `${uiHead(token, archiveRetentionDays)}<script src="/app.js"></script></body></html>`;
}

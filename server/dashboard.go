package main

import (
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

func (b *bridge) authorizedDashboard(response http.ResponseWriter, request *http.Request) bool {
	if !b.dashboardEnabled || b.dashboardToken == "" {
		writeAPIError(response, http.StatusNotFound, "dashboard is disabled")
		return false
	}
	const prefix = "Bearer "
	header := request.Header.Get("Authorization")
	provided := strings.TrimPrefix(header, prefix)
	if !strings.HasPrefix(header, prefix) || len(provided) != len(b.dashboardToken) ||
		subtle.ConstantTimeCompare([]byte(provided), []byte(b.dashboardToken)) != 1 {
		response.Header().Set("WWW-Authenticate", "Bearer")
		writeAPIError(response, http.StatusUnauthorized, "unauthorized")
		return false
	}
	return true
}

func (b *bridge) authorizedAPIOrDashboard(response http.ResponseWriter, request *http.Request) bool {
	const prefix = "Bearer "
	header := request.Header.Get("Authorization")
	if !strings.HasPrefix(header, prefix) {
		response.Header().Set("WWW-Authenticate", "Bearer")
		writeAPIError(response, http.StatusUnauthorized, "unauthorized")
		return false
	}
	provided := strings.TrimPrefix(header, prefix)
	if len(provided) == len(b.apiToken) && subtle.ConstantTimeCompare([]byte(provided), []byte(b.apiToken)) == 1 {
		return true
	}
	if b.dashboardEnabled && b.dashboardToken != "" &&
		len(provided) == len(b.dashboardToken) && subtle.ConstantTimeCompare([]byte(provided), []byte(b.dashboardToken)) == 1 {
		return true
	}
	response.Header().Set("WWW-Authenticate", "Bearer")
	writeAPIError(response, http.StatusUnauthorized, "unauthorized")
	return false
}

func (b *bridge) dashboardPage(response http.ResponseWriter, request *http.Request) {
	if !b.dashboardEnabled {
		writeAPIError(response, http.StatusNotFound, "dashboard is disabled")
		return
	}
	response.Header().Set("Content-Type", "text/html; charset=utf-8")
	response.Header().Set("Cache-Control", "no-store")
	response.Header().Set("X-Content-Type-Options", "nosniff")
	response.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; connect-src 'self'")
	_, _ = response.Write([]byte(dashboardHTML))
}

func (b *bridge) dashboardOverview(response http.ResponseWriter, request *http.Request) {
	if !b.authorizedDashboard(response, request) {
		return
	}
	response.Header().Set("Cache-Control", "no-store")
	response.Header().Set("X-Content-Type-Options", "nosniff")

	// Best-effort cached balance fetch (60s TTL) without failing overview if offline.
	if b.terra != nil && b.visualAICfg.terraEnabled() {
		_, _ = b.terra.FetchBalance(request.Context(), b.costLedger)
	}

	var usage costSnapshot
	if b.costLedger != nil {
		usage = b.costLedger.Snapshot()
	}
	var workflows []savedWorkflow
	if b.workflows != nil {
		workflows = b.workflows.List()
	}
	tasks := b.visualTasks.listAll()

	b.sessionsM.RLock()
	var browser []string
	var browserDetails []browserSessionStatus
	for _, s := range b.sessions {
		s.browserMu.Lock()
		if s.browserState != "" {
			label := s.browserState
			if s.browserMode != "" {
				label += " (" + s.browserMode + ")"
			}
			browser = append(browser, label)
			browserDetails = append(browserDetails, browserSessionStatus{
				Phase:     s.browserState,
				Mode:      s.browserMode,
				Autopilot: s.browserAutopilot,
				UpdatedAt: s.browserUpdatedAt,
			})
		}
		s.browserMu.Unlock()
	}
	b.sessionsM.RUnlock()
	payload := map[string]any{
		"expaibr":        browser,
		"expaibr_status": browserDetails,
		"generated_at": time.Now().UTC(),
		"routing": map[string]any{
			"native_enabled":    true,
			"gemini_configured": b.ai != nil && b.ai.apiKey != "",
			"gemini_model":      b.aiConfig.model,
			"visual_provider":   b.visualAICfg.provider,
			"luna_model":        b.visualAICfg.lunaModel, "luna_enabled": b.visualAICfg.lunaEnabled,
			"decisions_model": b.visualAICfg.decisionsModel, "decisions_enabled": b.visualAICfg.decisionsEnabled,
			"terra_model": b.visualAICfg.escalationModel, "terra_escalation": b.visualAICfg.escalationEnabled,
			"visual_configured": b.visualAICfg.visualPrimary() == "azure" && b.visualAICfg.azureConfigured() || b.visualAICfg.visualPrimary() == "aicredits" && b.visualAICfg.terraEnabled(),
			"visual_model": func() string {
				if b.visualAICfg.visualPrimary() == "azure" {
					return b.visualAICfg.azureModel
				}
				return b.visualAICfg.model
			}(),
			"azure_configured":         b.visualAICfg.azureConfigured(),
			"azure_model":              b.visualAICfg.azureModel,
			"visual_primary_provider":  b.visualAICfg.visualPrimary(),
			"visual_fallback_provider": b.visualAICfg.fallbackProvider,
			"computer_tool_active":     b.terra != nil && b.terra.supportsComputerTool(),
			"store_responses":          b.visualAICfg.storeResponses,
			"reasoning_effort":         b.visualAICfg.reasoningEffort,
			"siri_fresh_reply_pct":     b.siriPersonality.freshPercent,
			"siri_reply_refresh_hrs":   int(b.siriPersonality.refreshInterval.Hours()),
		},
		"usage":     usage,
		"tasks":     tasks,
		"workflows": workflows,
	}
	response.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(response).Encode(payload)
}

func (b *bridge) listVisualTasks(response http.ResponseWriter, request *http.Request) {
	if !b.authorizedAPIOrDashboard(response, request) {
		return
	}
	response.Header().Set("Cache-Control", "no-store")
	response.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(response).Encode(map[string]any{"tasks": b.visualTasks.listAll()})
}

func (b *bridge) pauseVisualTask(response http.ResponseWriter, request *http.Request) {
	if !b.authorizedAPIOrDashboard(response, request) {
		return
	}
	response.Header().Set("Cache-Control", "no-store")
	task, err := b.visualTasks.getAny(request.PathValue("taskID"))
	if err != nil {
		writeAPIError(response, http.StatusNotFound, "visual task not found")
		return
	}
	task.pause(time.Now())
	response.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(response).Encode(task.snapshot())
}

func (b *bridge) resumeVisualTask(response http.ResponseWriter, request *http.Request) {
	if !b.authorizedAPIOrDashboard(response, request) {
		return
	}
	response.Header().Set("Cache-Control", "no-store")
	task, err := b.visualTasks.getAny(request.PathValue("taskID"))
	if err != nil {
		writeAPIError(response, http.StatusNotFound, "visual task not found")
		return
	}
	task.resume(time.Now())
	response.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(response).Encode(task.snapshot())
}

func (b *bridge) listWorkflows(response http.ResponseWriter, request *http.Request) {
	if !b.authorizedAPIOrDashboard(response, request) {
		return
	}
	response.Header().Set("Cache-Control", "no-store")
	var items []savedWorkflow
	if b.workflows != nil {
		items = b.workflows.List()
	} else {
		items = []savedWorkflow{}
	}
	response.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(response).Encode(map[string]any{"workflows": items})
}

func (b *bridge) updateWorkflow(response http.ResponseWriter, request *http.Request) {
	if !b.authorizedAPIOrDashboard(response, request) {
		return
	}
	response.Header().Set("Cache-Control", "no-store")
	var body struct {
		Enabled *bool `json:"enabled"`
	}
	if !decodeJSONRequest(response, request, &body) || body.Enabled == nil {
		if body.Enabled == nil {
			writeAPIError(response, http.StatusBadRequest, "enabled boolean is required")
		}
		return
	}
	id := request.PathValue("workflowID")
	if b.workflows == nil || !b.workflows.SetEnabled(id, *body.Enabled) {
		writeAPIError(response, http.StatusNotFound, "workflow not found")
		return
	}
	response.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(response).Encode(map[string]any{"id": id, "enabled": *body.Enabled})
}

func (b *bridge) deleteWorkflow(response http.ResponseWriter, request *http.Request) {
	if !b.authorizedAPIOrDashboard(response, request) {
		return
	}
	response.Header().Set("Cache-Control", "no-store")
	id := request.PathValue("workflowID")
	if b.workflows == nil || !b.workflows.Delete(id) {
		writeAPIError(response, http.StatusNotFound, "workflow not found")
		return
	}
	response.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(response).Encode(map[string]any{"deleted": true, "id": id})
}

const dashboardHTML = `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>ExperienceAI Control Overview</title>
<style>
body{margin:0;background:#09141f;color:#eef2ff;font:14px/1.45 system-ui,Segoe UI,sans-serif;padding:24px}
h1,h2{margin:0 0 12px;font-weight:600}
.grid{display:grid;grid-template-columns:repeat(auto-fit,minmax(220px,1fr));gap:14px;margin-bottom:20px}
.card{background:#112230;border:1px solid #283e50;border-radius:14px;padding:16px}
.muted{color:#9bb2c9;font-size:12px}
.val{font-size:22px;font-weight:600;margin-top:4px}
table{width:100%;border-collapse:collapse;font-size:13px}
th,td{padding:8px 6px;border-bottom:1px solid #223546;text-align:left}
button,input{background:#192f40;color:#eef2ff;border:1px solid #355068;border-radius:8px;padding:6px 10px}
button{cursor:pointer}
.badge{padding:2px 8px;border-radius:99px;background:#22384c;font-size:11px;font-weight:600}
.ok{background:#163a39;color:#71e9d7}.warn{background:#3d2f18;color:#ffd08f}.bad{background:#41242d;color:#ffa8b3}
</style></head><body>
<div style="display:flex;justify-content:space-between;align-items:center;margin-bottom:16px;flex-wrap:wrap;gap:8px">
  <h1>ExperienceAI · Hybrid AI Overview</h1>
  <div><input id="tok" type="password" placeholder="Dashboard Bearer Token"> <button onclick="loadAll()">Load</button></div>
</div>
<div id="err" class="muted" style="color:#ffa8b3;margin-bottom:12px"></div>
<div id="expaibr" class="muted"></div>
<div class="grid">
  <div class="card"><div class="muted">AICredits INR Balance</div><div class="val" id="bal">—</div><div class="muted" id="balMeta"></div></div>
  <div class="card"><div class="muted">Today Visual Spend</div><div class="val" id="spend">—</div><div class="muted" id="budgetMeta"></div></div>
  <div class="card"><div class="muted">Visual Provider</div><div class="val" id="vprov">—</div><div class="muted" id="vmeta"></div></div>
  <div class="card"><div class="muted">Ordinary Reasoning</div><div class="val" id="gmodel">—</div><div class="muted">Native commands: 0 AI calls</div></div>
</div>
<div class="card" style="margin-bottom:16px"><h2>Tasks</h2><table><thead><tr><th>State</th><th>Provider</th><th>Objective</th><th>Plan</th><th>Steps (Done / Left)</th><th>Elapsed</th><th>Tokens</th><th>Cost (INR)</th><th>Controls</th></tr></thead><tbody id="tasks"></tbody></table></div>
<div class="card" style="margin-bottom:16px"><h2>Provider Usage</h2><table><thead><tr><th>Provider</th><th>Requests</th><th>Input / Output Tokens</th><th>Avg Latency</th><th>Estimated Cost</th><th>Successful / Failed</th><th>Fallback Events</th></tr></thead><tbody id="providers"></tbody></table><div class="muted">Azure cost estimate is unavailable until Azure pricing is configured. AICredits uses its INR ledger.</div></div>
<div class="card" style="margin-bottom:16px"><h2>Saved Workflows</h2><table><thead><tr><th>Enabled</th><th>Name</th><th>Steps</th><th>Uses</th><th>Controls</th></tr></thead><tbody id="wfs"></tbody></table></div>
<div class="card"><h2>Recent Usage History</h2><table><thead><tr><th>Time</th><th>Provider</th><th>Model</th><th>In / Out Tokens</th><th>Cost (INR)</th><th>Outcome</th></tr></thead><tbody id="hist"></tbody></table></div>
<script>
const el=id=>document.getElementById(id);
const hdr=()=>{const t=el('tok').value.trim();if(t)sessionStorage.setItem('dash_tok',t);return{'Authorization':'Bearer '+(t||sessionStorage.getItem('dash_tok')||''),'Content-Type':'application/json'};};
const esc=s=>String(s??'').replace(/[&<>"']/g,c=>({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));
async function api(p,opt={}){const r=await fetch(p,{...opt,headers:hdr()});if(!r.ok)throw new Error(r.status+' '+(await r.text()));return r.json();}
function badge(s){const c=s==='completed'?'ok':(s==='failed'||s==='cancelled'||s==='timed_out'||s==='budget_exhausted'||s==='provider_unavailable'?'bad':'warn');return '<span class="badge '+c+'">'+esc(s)+'</span>';}
async function loadAll(){
  el('err').textContent='';
  try{
    const d=await api('/api/v1/dashboard/overview');
    el('expaibr').textContent=(d.expaibr||[]).length?'EXPaiBr · '+d.expaibr.join(' · '):'';
    const u=d.usage||{},r=d.routing||{};
    el('bal').textContent=u.balance_inr!=null?('₹'+u.balance_inr.toFixed(2)):'N/A';
    el('balMeta').textContent=u.credits_exhausted?'Credits exhausted':'Cached live wallet balance';
    el('spend').textContent='₹'+(u.daily_spent_inr||0).toFixed(4);
    el('budgetMeta').textContent='Daily cap ₹'+(u.daily_budget_inr||0)+' · Per-task ₹'+(u.task_budget_inr||0);
    el('vprov').textContent=r.visual_configured?r.visual_model:(r.gemini_configured?'Gemini Visual':'Disabled');
    el('vmeta').textContent='Computer tool: '+(r.computer_tool_active?'active':'typed fallback')+' · Store: '+r.store_responses;
    el('gmodel').textContent=r.gemini_configured?r.gemini_model:'Disabled';
    el('providers').innerHTML=Object.entries(u.providers||{}).map(([name,p])=>'<tr><td>'+esc(name)+(name===r.visual_primary_provider?' (active)':'')+'</td><td>'+p.requests+'</td><td>'+p.input_tokens+' / '+p.output_tokens+'</td><td>'+p.average_latency_ms+' ms</td><td>₹'+(p.cost_inr||0).toFixed(4)+'</td><td>'+p.successful_calls+' / '+p.failed_calls+'</td><td>'+(p.fallback_events||0)+'</td></tr>').join('')||'<tr><td colspan="7" class="muted">No inference usage recorded.</td></tr>';
    el('tasks').innerHTML=(d.tasks||[]).map(t=>{const cp=t.checkpoint||{};
    const m=t.execution||{};
    const phases=t.phase_timings||{};
    const metrics=[m.step,'Decisions '+(m.decision_requests||0)+' / '+(m.decision_reason||'idle'),'Inventories skipped '+(m.inventories_deduplicated||0),...['action_execution','final_verification','task_completion'].filter(k=>phases[k]).map(k=>k.replaceAll('_',' ')+' '+phases[k].total_ms+' ms'),m.mode+(m.fps?' '+m.fps+' fps':''),'Frames captured / sent '+(m.captured||0)+' / '+(m.transmitted||0),'Verified actions '+(m.verified||0),'Context items removed '+(m.context_items_removed||0),m.confidence?'Confidence '+Math.round(m.confidence*100)+'%':'',m.fallback,m.evidence].filter(Boolean).map(esc).join('<br>');
    const done=(cp.completed_steps||[]).length;const left=(cp.remaining_steps||[]).length;const sec=((t.elapsed_ms||0)/1000).toFixed(1)+'s';const tu=t.token_usage||{};const steps=((t.plan||{}).steps||[]).map(s=>s.id+': '+s.goal+' ['+s.status+']').join(' · ');const active=t.status==='queued'||t.status==='running'||t.status==='paused'||t.status==='waiting_for_application';return '<tr><td>'+badge(t.status)+'</td><td>'+esc(t.execution_backend||t.provider||'gemini')+'</td><td>'+esc(t.objective)+'<div class="muted">'+metrics+'</div></td><td>'+esc(steps||'—')+'</td><td>'+done+' / '+left+'</td><td>'+sec+'</td><td>'+(tu.prompt_tokens||0)+' / '+(tu.candidate_tokens||0)+'</td><td>₹'+((t.estimated_cost_inr||0).toFixed(4))+'</td><td>'+(t.status==='running'?'<button onclick="taskOp(\''+esc(t.task_id)+'\',\'pause\')">Pause</button> ':'')+(t.status==='paused'?'<button onclick="taskOp(\''+esc(t.task_id)+'\',\'resume\')">Resume</button> ':'')+(active?'<button onclick="taskCancel(\''+esc(t.task_id)+'\')">Cancel</button>':'')+'</td></tr>';}).join('')||'<tr><td colspan="9" class="muted">No tasks yet.</td></tr>';
    el('wfs').innerHTML=(d.workflows||[]).map(w=>'<tr><td>'+badge(w.enabled?'enabled':'disabled')+'</td><td>'+esc(w.name)+'</td><td>'+(w.steps||[]).length+'</td><td>'+(w.success_count||0)+' ok / '+(w.failure_count||0)+' fail</td><td><button onclick="wfToggle(\''+esc(w.id)+'\','+(!w.enabled)+')">'+(w.enabled?'Disable':'Enable')+'</button> <button onclick="wfDel(\''+esc(w.id)+'\')">Delete</button></td></tr>').join('')||'<tr><td colspan="5" class="muted">No saved workflows.</td></tr>';
    el('hist').innerHTML=(u.history||[]).map(h=>'<tr><td>'+esc(new Date(h.timestamp).toLocaleTimeString())+'</td><td>'+esc(h.provider)+'</td><td>'+esc(h.model)+'</td><td>'+h.input_tokens+' / '+h.output_tokens+'</td><td>₹'+(h.cost_inr||0).toFixed(4)+'</td><td>'+esc(h.outcome)+'</td></tr>').join('')||'<tr><td colspan="6" class="muted">No usage recorded yet.</td></tr>';
  }catch(e){el('err').textContent=e.message;}
}
async function taskOp(id,op){await api('/api/v1/tasks/'+encodeURIComponent(id)+'/'+op,{method:'POST'});loadAll();}
async function taskCancel(id){await api('/api/v1/tasks/'+encodeURIComponent(id),{method:'DELETE'});loadAll();}
async function wfToggle(id,en){await api('/api/v1/workflows/'+encodeURIComponent(id),{method:'PATCH',body:JSON.stringify({enabled:en})});loadAll();}
async function wfDel(id){await api('/api/v1/workflows/'+encodeURIComponent(id),{method:'DELETE'});loadAll();}
const saved=sessionStorage.getItem('dash_tok');if(saved){el('tok').value=saved;loadAll();}
</script></body></html>`

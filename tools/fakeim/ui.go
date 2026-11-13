package main

import "net/http"

func (s *server) ui(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(uiPage))
}

// A read-only page: polls /sim/outbox and lists what the bot sent, grouped by platform and conversation.
const uiPage = `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><title>fakeim</title>
<style>
body{font:14px/1.45 system-ui,sans-serif;margin:16px;background:#f4f5f7;color:#1c1e21}
h1{font-size:18px;margin:0 0 4px} .sub{color:#666;margin-bottom:12px}
h2{font-size:15px;margin:18px 0 6px;text-transform:capitalize}
h3{font-size:13px;margin:10px 0 4px;color:#555;font-weight:600}
.card{background:#fff;border:1px solid #d9dce1;border-left:5px solid #9aa0a6;border-radius:4px;padding:8px 10px;margin:6px 0;max-width:720px}
.meta{font-size:11px;color:#888;display:flex;gap:10px;flex-wrap:wrap}
.title{font-weight:600;margin:2px 0}
table{border-collapse:collapse;margin:4px 0} td{padding:1px 10px 1px 0;vertical-align:top} td:first-child{color:#666}
.btns{margin-top:6px;display:flex;gap:6px;flex-wrap:wrap}
.btn{border:1px solid #888;border-radius:3px;padding:1px 8px;font-size:12px;background:#fafafa}
.btn.off{color:#aaa;border-color:#ccc;background:#eee;text-decoration:line-through}
.footer{margin-top:4px;font-style:italic;color:#444}
.toast{margin-top:4px;color:#0a6}
.warn{margin-top:4px;color:#b00;font-size:12px}
.text{white-space:pre-wrap}
.upd{background:#fde9a8;border-radius:3px;padding:0 5px}
.empty{color:#888}
</style></head><body>
<h1>fakeim</h1>
<div class="sub">Simulated IM platforms, not real. Read-only view of what the bot sent (refreshes every 2 s). <span id="state"></span></div>
<div id="out"></div>
<script>
var tones={red:'#d93025',orange:'#f57c00',yellow:'#e0b400',blue:'#1a73e8',green:'#188038',grey:'#80868b',gray:'#80868b',purple:'#8e24aa',turquoise:'#00897b',wathet:'#4fc3f7',indigo:'#3949ab',carmine:'#c2185b',violet:'#7e57c2'};
function el(tag,cls,text){var e=document.createElement(tag);if(cls)e.className=cls;if(text!==undefined&&text!==null)e.textContent=text;return e}
function render(items){
  var out=document.getElementById('out');out.textContent='';
  if(!items.length){out.appendChild(el('div','empty','The outbox is empty.'));return}
  var by={};
  items.forEach(function(m){var p=by[m.platform]=by[m.platform]||{};var k=m.chat?'group '+m.chat:'direct '+m.user;(p[k]=p[k]||[]).push(m)});
  Object.keys(by).forEach(function(p){
    out.appendChild(el('h2','',p));
    Object.keys(by[p]).forEach(function(k){
      out.appendChild(el('h3','',k));
      by[p][k].forEach(function(m){
        var c=el('div','card');c.style.borderLeftColor=tones[m.tone]||'#9aa0a6';
        var meta=el('div','meta');
        meta.appendChild(el('span','',m.kind+' '+m.id));
        if(m.ref&&m.ref!==m.id)meta.appendChild(el('span','','ref '+m.ref));
        meta.appendChild(el('span','',new Date(m.created).toLocaleTimeString()));
        if(m.updates)meta.appendChild(el('span','upd','updated x'+m.updates+' at '+new Date(m.updated).toLocaleTimeString()));
        c.appendChild(meta);
        if(m.title)c.appendChild(el('div','title',m.title));
        if(m.fields&&m.fields.length){var t=el('table');m.fields.forEach(function(f){var r=el('tr');r.appendChild(el('td','',f.name));r.appendChild(el('td','',f.value));t.appendChild(r)});c.appendChild(t)}
        if(m.text)c.appendChild(el('div','text',m.text));
        if(m.buttons&&m.buttons.length){var b=el('div','btns');m.buttons.forEach(function(x){var e=el('span','btn'+(x.disabled?' off':''),'['+x.index+'] '+x.text);e.title=x.token;b.appendChild(e)});c.appendChild(b)}
        if(m.link)c.appendChild(el('div','meta','link '+m.link));
        if(m.footer)c.appendChild(el('div','footer',m.footer));
        (m.toasts||[]).forEach(function(t){c.appendChild(el('div','toast','toast: '+t))});
        (m.warnings||[]).forEach(function(t){c.appendChild(el('div','warn','warning: '+t))});
        out.appendChild(c);
      });
    });
  });
}
function tick(){
  fetch('/sim/outbox').then(function(r){return r.json()}).then(function(d){render(d.items)}).catch(function(){});
  fetch('/sim/state').then(function(r){return r.json()}).then(function(s){
    document.getElementById('state').textContent=Object.keys(s).map(function(p){return p+': '+(s[p].connected?'connected':(p==='wecom'?'callback only':'not connected'))}).join(' | ');
  }).catch(function(){});
}
tick();setInterval(tick,2000);
</script></body></html>`

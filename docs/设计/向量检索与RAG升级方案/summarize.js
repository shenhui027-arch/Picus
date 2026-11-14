const d=JSON.parse(require('fs').readFileSync(process.argv[2]||'rageval-关键词基线.json','utf8'));
console.log('docs',d.documents);
const c={};
for(const q of d.queries){const k=q.cat;c[k]=c[k]||{n:0,top1:0,top5:0,zero:0,anyMode:0};const v=c[k];v.n++;
 if(q.topic===''){ if(q.total===0)v.top1++; } else { if(q.rank===1)v.top1++; if(q.rank>0&&q.rank<=5)v.top5++; if(q.total===0)v.zero++; }
 if(q.match==='any')v.anyMode++;
 console.log([q.cat,q.q,q.topic,'tot='+q.total,q.match,'rank='+q.rank,((q.top||[''])[0]||'').slice(0,60),'gold§'+(q.gold_heading||''),q.bad_request||''].join(' | '));}
console.log(JSON.stringify(c));
console.log(JSON.stringify(d.chunk_stats,null,0));
for(const s of d.short_samples)console.log('S',s.slice(0,110));
for(const s of d.table_samples)console.log('T',s.slice(0,220));

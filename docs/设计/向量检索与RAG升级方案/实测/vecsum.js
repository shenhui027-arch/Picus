const fs=require('fs');const d=JSON.parse(fs.readFileSync(process.argv[2]));const R=d.results;
const methods=Object.keys(R[0].Ranks).filter(m=>process.argv[3]?new RegExp(process.argv[3]).test(m):true);
const cats=[...new Set(R.map(r=>r.Cat))];
console.log(`model ${d.model}, chunks ${d.chunks}, embed ${d.embed_seconds.toFixed(0)}s`);
console.log('| 方法 | 第1名(53) | 前5(53) | 零结果 | 负例返回空(3) | 丢失前5命中 | A/I 名次变差 | '+cats.filter(c=>!c.startsWith('J')).map(c=>c.slice(0,1)+' 前5').join(' | ')+' |');
for(const m of methods){let t1=0,t5=0,z=0,neg=0,lost=0,worse=0;const per={};
 for(const r of R){const k=r.Ranks[m],kw=r.Ranks.keyword;
  if(r.Topic===''){if(r.Counts[m]===0)neg++;continue}
  if(k===1)t1++;if(k>=1&&k<=5){t5++;per[r.Cat]=(per[r.Cat]||0)+1}if(r.Counts[m]===0)z++;
  if(kw>=1&&kw<=5&&!(k>=1&&k<=5))lost++;
  if(/^[AI]/.test(r.Cat)&&kw>0&&(k===0||k>kw))worse++;}
 console.log(`| ${m} | ${t1} | ${t5} | ${z} | ${neg} | ${lost} | ${worse} | `+cats.filter(c=>!c.startsWith('J')).map(c=>per[c]||0).join(' | ')+' |');}
if(process.argv[4]){const m=process.argv[4];for(const r of R){const k=r.Ranks[m],kw=r.Ranks.keyword;if(k!==kw)console.log(`${r.Cat} ${r.Q}: keyword ${kw} → ${m} ${k}  (topsim ${JSON.stringify(r.TopSim)})`)}}

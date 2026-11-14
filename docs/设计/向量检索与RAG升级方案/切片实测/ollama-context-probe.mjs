import fs from 'node:fs';
const post = async (url, body) => (await fetch(url, {method:'POST', headers:{'Content-Type':'application/json'}, body: JSON.stringify(body)})).json();
const tok = async s => (await post('http://127.0.0.1:11435/tokenize', {content:s, add_special:false})).tokens;
const detok = async t => (await post('http://127.0.0.1:11435/detokenize', {tokens:t})).content;
const doc = fs.readFileSync(process.argv[2], 'utf8');
let long = doc; while ((await tok(long)).length < 3000) long += '\n\n' + doc;
const t = await tok(long);
const cos = (a, b) => { let d=0,x=0,y=0; for (let i=0;i<a.length;i++){d+=a[i]*b[i];x+=a[i]*a[i];y+=b[i]*b[i];} return d/Math.sqrt(x*y); };
const full = {};
for (const port of [11434, 11436]) {
  const rows = [];
  let prev;
  for (const n of [500, 1000, 1500, 2000, 2040, 2044, 2045, 2046, 2047, 2048, 2100, 3000]) {
    const text = await detok(t.slice(0, n));
    const real = (await tok(text)).length;
    const j = await post(`http://127.0.0.1:${port}/v1/embeddings`, {model:'bge-m3', input:text});
    const v = j.data[0].embedding;
    rows.push({sent_tokens: real, prompt_tokens: j.usage?.prompt_tokens, cos_vs_prev: prev ? +cos(prev, v).toFixed(6) : null});
    prev = v;
  }
  full[port] = rows;
}
console.log(JSON.stringify(full));

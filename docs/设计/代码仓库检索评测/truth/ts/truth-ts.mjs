// 用 TypeScript LanguageService 的 findReferences 生成 JS/TS 符号真值（仅用于评测）。
// 用法：node truth-ts.mjs <仓库根目录> <仓库名> > out.json
// typescript 位置：环境变量 TS_TOOLS（默认 C:/rt/code-eval/ts-tools）下的 node_modules。
import fs from 'node:fs'
import path from 'node:path'
import { createRequire } from 'node:module'

const BS = String.fromCharCode(92)
const toolsDir = process.env.TS_TOOLS || 'C:/rt/code-eval/ts-tools'
const ts = createRequire(path.join(toolsDir, 'x.js'))('typescript')
const root = path.resolve(process.argv[2]).split(BS).join('/')
const repo = process.argv[3]

const EXT = /\.(js|ts|tsx|mjs|cjs|jsx)$/
const SKIP_DIR = new Set(['node_modules', '.git', 'dist', 'coverage'])
const files = []
;(function walk(dir) {
  for (const e of fs.readdirSync(dir, { withFileTypes: true })) {
    if (e.isDirectory()) { if (!SKIP_DIR.has(e.name)) walk(path.join(dir, e.name)) }
    else if (EXT.test(e.name)) files.push(path.join(dir, e.name).split(BS).join('/'))
  }
})(root)

const rel = (f) => path.relative(root, f).split(BS).join('/')
const inRepo = (f) => !f.includes('/node_modules/') && f.startsWith(root + '/')
const isTestPath = (r) =>
  /(^|\/)(test|tests|__tests__|test-d|examples|benchmarks)\//.test(r) || /\.(test|spec)\./.test(r)

const options = {
  allowJs: true, checkJs: false, noEmit: true, target: ts.ScriptTarget.ESNext,
  module: ts.ModuleKind.ESNext, moduleResolution: ts.ModuleResolutionKind.Bundler,
  jsx: ts.JsxEmit.Preserve, skipLibCheck: true, esModuleInterop: true,
}
const host = {
  getScriptFileNames: () => files,
  getScriptVersion: () => '1',
  getScriptSnapshot: (f) => fs.existsSync(f) ? ts.ScriptSnapshot.fromString(fs.readFileSync(f, 'utf8')) : undefined,
  getCurrentDirectory: () => root,
  getCompilationSettings: () => options,
  getDefaultLibFileName: (o) => ts.getDefaultLibFilePath(o),
  fileExists: ts.sys.fileExists, readFile: ts.sys.readFile,
  readDirectory: ts.sys.readDirectory, directoryExists: ts.sys.directoryExists,
  getDirectories: ts.sys.getDirectories,
}
const ls = ts.createLanguageService(host, ts.createDocumentRegistry())
const program = ls.getProgram()

const isFn = (n) => n && (ts.isArrowFunction(n) || ts.isFunctionExpression(n))
const unwrap = (n) => { while (n && (ts.isParenthesizedExpression(n) || ts.isAsExpression(n))) n = n.expression; return n }

const decls = [] // {node(name), kind, container, sf}
function addDecl(sf, nameNode, kind, container) {
  if (!nameNode || nameNode.text === undefined) return
  if (nameNode.text.length <= 1) return
  decls.push({ sf, nameNode, kind, container: container || '' })
}
for (const f of files) {
  const r = rel(f)
  if (isTestPath(r)) continue
  const sf = program.getSourceFile(f)
  if (!sf) { console.error('跳过（未加载）:', r); continue }
  const topLevel = (stmts) => {
    for (const st of stmts) {
      if (ts.isFunctionDeclaration(st)) addDecl(sf, st.name, 'function')
      else if (ts.isClassDeclaration(st)) {
        addDecl(sf, st.name, 'class')
        const cn = st.name?.text || ''
        for (const m of st.members) {
          if (ts.isMethodDeclaration(m) && (ts.isIdentifier(m.name) || ts.isPrivateIdentifier(m.name))) addDecl(sf, m.name, 'method', cn)
          else if (ts.isPropertyDeclaration(m) && ts.isIdentifier(m.name) && isFn(unwrap(m.initializer))) addDecl(sf, m.name, 'method', cn)
        }
      }
      else if (ts.isInterfaceDeclaration(st)) addDecl(sf, st.name, 'interface')
      else if (ts.isTypeAliasDeclaration(st)) addDecl(sf, st.name, 'type')
      else if (ts.isEnumDeclaration(st)) addDecl(sf, st.name, 'enum')
      else if (ts.isVariableStatement(st)) {
        for (const d of st.declarationList.declarations)
          if (ts.isIdentifier(d.name) && isFn(unwrap(d.initializer))) addDecl(sf, d.name, 'function')
      }
      else if (ts.isModuleDeclaration(st) && st.body && ts.isModuleBlock(st.body)) topLevel(st.body.statements)
      else if (ts.isExpressionStatement(st)) {
        const e = st.expression
        if (ts.isBinaryExpression(e) && e.operatorToken.kind === ts.SyntaxKind.EqualsToken &&
            ts.isPropertyAccessExpression(e.left) && isFn(unwrap(e.right)))
          addDecl(sf, e.left.name, 'function')
      }
    }
  }
  topLevel(sf.statements)
}

const out = []
let failed = 0
for (const d of decls) {
  let res
  try { res = ls.findReferences(d.sf.fileName, d.nameNode.getStart(d.sf)) }
  catch (e) { failed++; console.error('findReferences 失败:', rel(d.sf.fileName), d.nameNode.text, e.message); continue }
  const set = new Map()
  for (const rs of res || []) for (const ref of rs.references) {
    if (ref.isDefinition || !inRepo(ref.fileName)) continue
    const sf2 = program.getSourceFile(ref.fileName)
    if (!sf2) continue
    const line = sf2.getLineAndCharacterOfPosition(ref.textSpan.start).line + 1
    const p = rel(ref.fileName)
    set.set(p + ':' + line, { path: p, line })
  }
  const refs = [...set.values()].sort((a, b) => a.path < b.path ? -1 : a.path > b.path ? 1 : a.line - b.line)
  out.push({
    repo, name: d.nameNode.text, kind: d.kind, container: d.container,
    def: { path: rel(d.sf.fileName), line: d.sf.getLineAndCharacterOfPosition(d.nameNode.getStart(d.sf)).line + 1 },
    refs,
  })
}
out.sort((a, b) => a.def.path < b.def.path ? -1 : a.def.path > b.def.path ? 1 : a.def.line - b.def.line)
console.error(`${repo}: 文件 ${files.length}，声明 ${out.length}，失败 ${failed}`)
process.stdout.write(JSON.stringify(out, null, 1) + '\n')

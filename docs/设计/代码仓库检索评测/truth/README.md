# 符号真值（评测用）

用编译器级工具生成「定义位置 + 引用位置」，供对比 Picus 按名字匹配的符号索引。`symbol-truth.json` 是四个仓库的合并数组，每项 `{repo,name,kind,container,def:{path,line},refs:[{path,line}]}`，路径相对仓库根、正斜杠，引用按行去重。

## 重跑
- Go（Docker，需按 heavy 锁规则）：把仓库只读挂到 `/repo`，本目录 `go/` 挂到 `/src`，`golang:1.24-alpine` 内执行 `sh /src/run.sh <仓库名>`，标准输出即 JSON。依赖 `golang.org/x/tools v0.31.0`（BSD-3，仅评测用，`go/go.mod` 独立模块 `truthgo`）。
- TS/JS：`TS_TOOLS=C:/rt/code-eval/ts-tools node ts/truth-ts.mjs <仓库根> <仓库名>`。`typescript@5`（实测 5.9.3，Apache-2.0）装在 `C:\rt\code-eval\ts-tools`，不在本目录。

## 口径
- Go：`packages.Load("./...", Tests:true)`；声明取非 `_test.go`、非 `_examples/` 文件的包级函数/方法/类型（跳过 `_`、`init`、`main`、单字符名）；引用遍历所有包变体（含测试包）的 `Info.Uses`，以定义位置为键归并（普通包与测试包变体的对象指针不同），泛型方法用 `Origin()`。接口满足、反射、字符串等不算引用。
- TS/JS：`createLanguageService`（allowJs，checkJs 关）；声明取非测试文件（路径含 test/ tests/ __tests__/ test-d/ examples/ benchmarks/ 或 .test./.spec.）模块顶层的 function/class/interface/type/enum、类方法（含 `#私有`）、值为函数的变量/类属性、`a.b = function` 形式的成员赋值（名取属性名，container 为空）；引用取 `findReferences` 中 `isDefinition=false` 且在仓库内（非 node_modules）的条目。

## 统计（声明数 / 引用行总数）
| 仓库 | 声明 | 引用行 |
|---|---|---|
| go-chi_chi | 228 | 1370 |
| gorilla_mux | 127 | 1358 |
| expressjs_express | 60 | 79 |
| sindresorhus_ky | 174 | 1359 |

## 跳过 / 注意
- Go：两个仓库 `packages.Load` 均无包错误，无跳过的包；chi 的 `_examples` 是独立模块，`./...` 本就不含，且按口径排除。
- TS：`test-d/`（类型测试）按测试目录排除；`dist/`、`coverage/`、`node_modules/` 不入工程。
- express 有 37/60 个声明引用为 0：`res.xxx = function`、`app.xxx = function` 这类动态挂载的成员，TypeScript 对 JS 里动态对象的属性无法跨文件解析，这是工具的上限，不是脚本漏算；对比时 express 的引用召回应单独看待。

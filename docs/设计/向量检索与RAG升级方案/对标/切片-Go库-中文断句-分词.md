# 切片所需的 Go 生态能力、中文断句做法、精确 token 计数（调研，2026-11-14）

约束：Go 1.24、不能用 cgo、依赖只用 MIT / BSD / ISC / Apache-2.0 / 0BSD。本文只读网页，没有克隆仓库，也没有拷贝源码。描述源码行为时用的是自己的话。

记号说明：
- 「API」指 `api.github.com/repos/<owner>/<repo>` 返回的数据，包括 `license.spdx_id` 和 `pushed_at`。调研后半程触发了 GitHub API 匿名限流（pdfcpu 返回 403），之后改看 github.com 页面和 raw 文件。
- 「源码摘要」指用 WebFetch 读 raw 源码后让小模型做的行为描述。结论方向可信，细节（尤其「有 bug」一类判断）需要人工复核，文中会标「待人工复核」。
- 已有笔记只引用不重复：Go 中文分词库见 `中文关键词-重排-评测.md` §A7，langchaingo 和 pgvector-go 的基本信息见同文件 §B。LangChain、LlamaIndex、Chonkie、Docling 的切片行为见 `切片-框架与实证.md` §1–§4。

---

## 1. 精确 token 计数（bge-m3 / bge-reranker-v2-m3，XLM-R SentencePiece Unigram）

### 1.1 先确认要对齐的对象

- **bge-m3 仓库文件**：`sentencepiece.bpe.model` 5,069,051 字节（约 4.8 MiB），`tokenizer.json` 17,098,108 字节（约 16.3 MiB）。出处：https://huggingface.co/api/models/BAAI/bge-m3/tree/main
- **bge-m3 许可证**：HF 卡片标签 `license:mit`，cardData 也是 `mit`，lastModified 2024-07-03。出处：https://huggingface.co/api/models/BAAI/bge-m3 。分词器文件随模型仓库分发，没有单独声明许可证（未找到单独声明）。bge-reranker-v2-m3 是 apache-2.0，见已有笔记 §C。
- **文件名里有 "bpe"，但模型是 Unigram**。SentencePiece 的 `ModelProto` 由三部分组成：`pieces`（每个 piece 带分值和类型）、`trainer_spec.model_type`（UNIGRAM=1 是默认值，另有 BPE=2、WORD=3、CHAR=4）、`normalizer_spec`（含 `precompiled_charsmap`、`add_dummy_prefix`、`remove_extra_whitespaces`、`escape_whitespaces`）。piece 类型有 NORMAL、UNKNOWN、CONTROL、USER_DEFINED、UNUSED、BYTE 六种。proto 文件本身是 Apache-2.0。出处：https://raw.githubusercontent.com/google/sentencepiece/master/src/sentencepiece_model.proto 。[未核实] bge-m3 这个 `.model` 的 `model_type` 字段实际取值：本次没有解析文件。XLM-R 用 Unigram 是业界共识，但这里没有从文件本身读到。
- **HF `tokenizer.json` 的 XLM-R 转换结构**（transformers 当前 `convert_slow_tokenizer.py`）：
  - normalizer：模型带 charsmap 时先跑 Precompiled（charsmap），再去掉尾部空白，再把 2 个以上连续空格替换为 "▁"，这一步用的是正则 Replace。
  - pre_tokenizer：Metaspace（"▁"，带 prepend_scheme）。
  - post_processor：`<s> $A </s>`。
  - 词表：前 4 个 id 重排为 `<s> <pad> </s> <unk>`，`<mask>` 放在末尾。

  出处：https://raw.githubusercontent.com/huggingface/transformers/main/src/transformers/convert_slow_tokenizer.py 。[未核实] bge-m3 的 `tokenizer.json` 生成于 2024 年，转换器后来有改动，它的 normalizer 是否就是上面这一串，没有打开 17 MB 文件确认。
- **对计数的含义**：只要「数量」，id 偏移可以不管。单段文本的 token 数 = 正文 piece 数 + 2（`<s>`、`</s>`）。

### 1.2 候选库逐个核对

**① sugarme/tokenizer**（HF tokenizers 的纯 Go 移植）
- 纯 Go：README 写 "pure Go package"。直接依赖：emirpasic/gods（BSD-2，见 https://github.com/emirpasic/gods ）、patrickmn/go-cache（pkg.go.dev 标 MIT）、rivo/uniseg（MIT）、schollz/progressbar/v2（pkg.go.dev 标 MIT）、sugarme/regexpset（页面标 Apache-2.0，见 https://github.com/sugarme/regexpset ）、golang.org/x/sync、golang.org/x/text。都不涉及 cgo。go.mod 声明 `go 1.23.0`（toolchain go1.24.4）。出处：https://raw.githubusercontent.com/sugarme/tokenizer/master/go.mod
- Unigram 支持：2025-08 合入。PR #61 "Add unigram tokenizer"、#62 加 Unigram 测试、#63 "Enable Precompiled Normalizer"；issue #44 "When Support Unigram?" 已关闭。出处：https://github.com/sugarme/tokenizer/issues?q=unigram 。`model/unigram/` 目录存在（https://api.github.com/repos/sugarme/tokenizer/contents/model/unigram ）。
- 加载 `tokenizer.json` 的覆盖面（源码摘要）：
  - model：处理 `BPE / WordPiece / WordLevel / Unigram`。Unigram 读取 `unk_id`、`byte_fallback`、`fuse_unk` 和 `vocab`（[piece, score] 数组）。
  - normalizer：处理 `Precompiled`（需要 base64 charsmap）、`Sequence`、`Replace`、`NFKC` 等。`Nmt` 未实现，会 panic。**`Replace` 的 Regex 分支疑似有误**，判断依据是摘要称它检查错了变量、还把模式当作普通字符串。待人工复核。这一点正好影响 XLM-R 的「连续空格→▁」那一步。
  - pre_tokenizer：处理 `Metaspace / Sequence / Split / ByteLevel` 等。

  出处：https://raw.githubusercontent.com/sugarme/tokenizer/master/pretrained/model.go ，https://raw.githubusercontent.com/sugarme/tokenizer/master/pretrained/normalizer.go ，https://raw.githubusercontent.com/sugarme/tokenizer/master/pretrained/pretokenizer.go
- 测试：Unigram 测试用的是手工小词表，用例移植自 Rust tokenizers。没有用 XLM-R 或 T5 的真实 `tokenizer.json` 对拍 HF 的 id。Precompiled 测试只有一个用例（™→TM、去掉控制字符）。出处：https://raw.githubusercontent.com/sugarme/tokenizer/master/model/unigram/unigram_test.go ，https://raw.githubusercontent.com/sugarme/tokenizer/master/normalizer/precompiled_test.go
- 维护：API 显示 pushed_at 2026-05-26、342 star、25 个 open issue、未归档。2026-11-03 有一个未合并的 PR #89（编码热路径减少分配）。没有 Release。出处：https://api.github.com/repos/sugarme/tokenizer
- 速度和内存：未找到数字。[推测] 加载 17 MB JSON 并建立约 25 万条词表 map，内存在数十 MB 量级。词表规模本次未核实，需要实测。
- 许可证：Apache-2.0。LICENSE：https://raw.githubusercontent.com/sugarme/tokenizer/master/LICENSE
- 结论：**待核实，是首选 PoC 对象**。用 bge-m3 的 `tokenizer.json` 跑 1000+ 条运维语料，对拍 TEI 或 llama.cpp 的 `/tokenize`（见 §1.4）。重点看连续空格、全角字符、emoji 和控制字符。

**② eliben/go-sentencepiece**
- 纯 Go，读 SentencePiece protobuf。README 原话："it only implements BPE tokenization since this is what Gemma uses"。也就是说**不支持 Unigram，XLM-R 不能用**。与 SentencePiece Python 绑定做过对拍（system_test.go），没有基准数字，没有 Release。出处：https://github.com/eliben/go-sentencepiece ，https://raw.githubusercontent.com/eliben/go-sentencepiece/main/README.md
- 维护：API 显示 pushed_at 2026-11-13、51 star。出处：https://api.github.com/repos/eliben/go-sentencepiece
- 许可证：Apache-2.0。LICENSE：https://raw.githubusercontent.com/eliben/go-sentencepiece/main/LICENSE
- 结论：**不能用**，因为它只支持 BPE。

**③ daulet/tokenizers**
- 是 HF Rust tokenizers 的 Go 绑定，**需要 cgo 并链接 `libtokenizers.a`**（README 写 "make build to build libtokenizers.a"，也可以用 Docker 构建或下载预编译包）。README 自报 CGO 解码开销为 2%–9%。出处：https://github.com/daulet/tokenizers
- 维护：API 显示 pushed_at 2026-03-30、229 star。出处：https://api.github.com/repos/daulet/tokenizers
- 许可证：MIT。LICENSE：https://raw.githubusercontent.com/daulet/tokenizers/main/LICENSE
- 结论：**不能用**，因为它需要 cgo。

**④ gomlx/go-huggingface**
- 它的 SentencePiece 是 "Go-only" 实现，但写明是给 Gemma 用的（同样是 BPE 方向）。HF `tokenizer.json` 则通过 daulet/tokenizers（cgo）加载。README 自称 "EXPERIMENTAL"。出处：https://github.com/gomlx/go-huggingface 。页面显示 Apache-2.0，LICENSE 文件未单独打开。
- 结论：**不能用**。纯 Go 那部分不支持 Unigram，支持 tokenizer.json 的那部分要 cgo。
- 附带一条：knights-analytics/hugot 的纯 Go 后端（GoMLX）"does not require any cgo dependencies"，但 README 没有说明分词器的实现。出处：https://github.com/knights-analytics/hugot 。未核实，不作为候选。

**⑤ vikesh-raj/go-sentencepiece-encoder，以及内嵌了它的 nlpodyssey/cybertron**
- 纯 Go。算法是 Unigram 式的 Viterbi：用 trie 做前缀匹配，在每个位置保留最高分路径，再回溯，并合并连续的 unk。读取 `.model` protobuf，只处理 NORMAL、USER_DEFINED、UNKNOWN、CONTROL 四类 piece：**BYTE 类型被跳过，`model_type` 不检查，`normalizer_spec` 和 `precompiled_charsmap` 都不读**。归一化是自己做的：去掉控制字符、空白统一成空格、再做 NFKC。这只是 XLM-R `nmt_nfkc` 的近似。（源码摘要）出处：https://raw.githubusercontent.com/vikesh-raj/go-sentencepiece-encoder/master/sentencepiece/sentencepiece.go ，https://raw.githubusercontent.com/vikesh-raj/go-sentencepiece-encoder/master/sentencepiece/sentencepiece_proto.go ，https://raw.githubusercontent.com/vikesh-raj/go-sentencepiece-encoder/master/sentencepiece/normalize.go 。摘要还指出 trie 插入和偏移计算可能有缺陷，待人工复核。
- 维护：vikesh-raj 版本 API 显示 pushed_at 2021-03-26、5 star，基本停更。cybertron 的 API 显示 BSD-2-Clause、pushed_at 2024-06-08。它在 `pkg/tokenizers/sentencepiece/internal/sentencepiece/` 下内嵌了同一份代码，并保留了 MIT LICENSE（Copyright 2020 Vikesh Raj C）。另有 sunhailin-Leo/go-sentencepiece-encoder，合并了上述几个来源，pkg.go.dev 标 MIT，v1.2.2 发布于 2022-05-26。出处：https://api.github.com/repos/vikesh-raj/go-sentencepiece-encoder ，https://api.github.com/repos/nlpodyssey/cybertron ，https://pkg.go.dev/github.com/sunhailin-Leo/go-sentencepiece-encoder
- 许可证：vikesh-raj 是 MIT，LICENSE：https://raw.githubusercontent.com/vikesh-raj/go-sentencepiece-encoder/master/LICENSE 。cybertron 是 BSD-2-Clause，LICENSE：https://raw.githubusercontent.com/nlpodyssey/cybertron/main/LICENSE ，内嵌部分的 LICENSE：https://raw.githubusercontent.com/nlpodyssey/cybertron/main/pkg/tokenizers/sentencepiece/internal/sentencepiece/LICENSE
- 结论：**不建议直接依赖**。项目已停更，归一化不完整，没有字节回退。它能证明的是：「Unigram 计数器 = 读 protobuf + trie + Viterbi」，规模很小，自己实现的风险低。

**⑥ zerfoo/ztoken**
- 纯 Go、零 CGo，能加载 HF `tokenizer.json`，支持 BPE 和 WordPiece。Unigram 只是在 BPE 分词器上调用 `SetScores` 实现的「类 unigram 打分」，**没有独立的 Unigram 类型**。pkg.go.dev 标 Apache-2.0，v1.0.0 发布于 2026-03-30。出处：https://pkg.go.dev/github.com/zerfoo/ztoken 。LICENSE 文件未打开。
- 结论：**待核实**，倾向于不能用。

### 1.3 用服务端回报做「精确计数 / 校准」

| 来源 | 能拿到什么 | 出处 |
|---|---|---|
| TEI `/tokenize` | 请求字段为 `inputs`（必填），可选 `add_special_tokens`（默认 true）和 `prompt_name`。返回二维数组，每个 token 含 `id`、`text`、`special`，可选 `start` 和 `stop`（字符偏移） | https://raw.githubusercontent.com/huggingface/text-embeddings-inference/main/docs/openapi.json |
| TEI `/v1/embeddings` | OpenAI 兼容响应，**必有** `usage.prompt_tokens` 和 `total_tokens` | 同上 |
| TEI `/embed` | 支持 `truncate` 和 `truncation_direction`（Left/Right） | 同上 |
| llama.cpp `/tokenize` | 请求字段为 `content`，可选 `add_special`（默认 false）、`parse_special`、`with_pieces`。返回 `tokens`：数组元素是 id，或 `{id, piece}` | https://raw.githubusercontent.com/ggml-org/llama.cpp/master/tools/server/README.md （只读了前 100k 字符；`/v1/embeddings` 是否带 usage 未读到） |
| Ollama `/api/embed` | 示例响应里有 `prompt_eval_count`。`truncate` 默认 true，可设为 false 让超长直接报错。**没有 tokenize 端点** | https://raw.githubusercontent.com/ollama/ollama/main/docs/api.md |

校准思路（只写思路）：
1. **离线标定**：从知识库抽样，每类文本抽几百段（中文正文、英文正文、命令和日志、代码、表格），调用 `/tokenize` 拿真实 token 数。按字符类别拟合线性系数：`tokens ≈ a·CJK字数 + b·拉丁词数 + c·数字串数 + d·标点数 + e`，每类文本一组系数。记录 P95 相对误差，作为切片预算的安全余量。
2. **在线回收**：每次嵌入调用都记录（估算值, `usage.prompt_tokens` 或 `prompt_eval_count`），定期重算系数，并对误差超阈值的文本类型告警。
3. **硬保护**：嵌入请求一律带 `truncate=true`（TEI 或 Ollama），防止超长报错；同时落日志，记下被截断的片段 id，用来回头修切片。
4. [推论] 重排模型按 512 token 打分时，query、passage 和 3 个特殊 token 共享这 512 个位置。所以片段的 token 上限要按「512 − 典型 query 长度 − 余量」设，不能直接拿嵌入模型的 8192。

---

## 2. 句子切分（Go 库与 UAX #29）

**① neurosnap/sentences**
- 方法：NLTK Punkt 的 Go 移植，无监督学习缩写、搭配和句首词。自带 13 种语言的训练数据（英、捷、荷、爱沙尼亚、芬、德、希、意、挪、波、葡、斯洛文尼亚、土）。作者说 "I have not tested this tokenizer in any other language besides English"，也说需要人帮忙维护。README 自报在 Brown 语料上 98.95%（NLTK 为 99.21%）。**README 没有提到中文或 CJK**。[推断] Punkt 依赖空格切出的词，不适合中文。出处：https://github.com/neurosnap/sentences
- 维护：API 显示 pushed_at 2026-10-05、473 star。出处：https://api.github.com/repos/neurosnap/sentences
- 许可证：MIT。LICENSE：https://raw.githubusercontent.com/neurosnap/sentences/master/LICENSE.md 。内置 Punkt 训练数据的来源许可证未核实。
- 结论：**不能用于中文**。英文缩写问题用一张小白名单就能覆盖，不值得引入它。

**② golang.org/x/text**
- v0.44.0（2026-11-09）的包列表里**没有任何分段包**（没有 segment，也没有 grapheme、word、sentence）。出处：https://pkg.go.dev/golang.org/x/text
- 结论：句子边界只能另找库。

**③ rivo/uniseg**
- 实现了 UAX #29 的字素、词、句边界和 UAX #14 换行。句子相关 API 有 `FirstSentence`、`FirstSentenceInString`，以及 `Step`/`StepString` 返回值里的 `MaskSentence` 位。不依赖标准库以外的包。pkg.go.dev 上的版本是 v0.4.7（2024-02-08）。README 写 UAX #14 对应 Unicode 18.0.0，但没写句子分段对应的 Unicode 版本。出处：https://github.com/rivo/uniseg ，https://pkg.go.dev/github.com/rivo/uniseg
- 维护：API 显示 pushed_at 2026-11-10、742 star。出处：https://api.github.com/repos/rivo/uniseg 。它已经是 sugarme/tokenizer 的依赖。
- 许可证：MIT。LICENSE：https://raw.githubusercontent.com/rivo/uniseg/master/LICENSE.txt
- 结论：**能用**。

**④ clipperhouse/uax29（v2）**
- 有 `sentences` 包，基于 Unicode 17，"We use the official Unicode test suites"。API 有 `FromString`、`FromBytes` 迭代器，迭代器提供 `Next / Value / Start / End`，其中 Start/End 是**字节偏移**；另有 `FromReader`（Scanner）和 `SplitFunc`。非法 UTF-8 属于未定义行为，但测试保证不会 panic 或死循环。pkg.go.dev 上 sentences 包是 v2.7.0（2026-02-16）。出处：https://github.com/clipperhouse/uax29 ，https://pkg.go.dev/github.com/clipperhouse/uax29/v2/sentences
- 维护：API 显示 pushed_at 2026-02-16、125 star。出处：https://api.github.com/repos/clipperhouse/uax29
- 许可证：MIT。LICENSE：https://raw.githubusercontent.com/clipperhouse/uax29/master/LICENSE
- 结论：**能用**。它直接给字节偏移，方便回写源码位置，比 uniseg 顺手。

**⑤ UAX #29 句子规则对中文和运维文本够不够用**

规范版本为 Revision 49 / Unicode 18.0.0（2026-09-01）。出处：https://www.unicode.org/reports/tr29/

字符归类（来源：Unicode 官方属性查询）：
- STerm：`。` U+3002、`！` U+FF01、`？` U+FF1F、`｡` U+FF61、`‼`、`⁇`。出处：https://util.unicode.org/UnicodeJsps/list-unicodeset.jsp?a=[:Sentence_Break=STerm:]
- ATerm（歧义句点）：`.`、`．` U+FF0E、U+2024、U+FE52。出处：TR29 Table 4。
- Close：`「」『』“”‘’（）【】《》"')` 全部属于 Close。出处：https://util.unicode.org/UnicodeJsps/list-unicodeset.jsp?a=[:Sentence_Break=Close:]
- SContinue：`；` `，` `、` `：` `;` `:` `,` `—` 都属于 SContinue。出处：https://util.unicode.org/UnicodeJsps/list-unicodeset.jsp?a=[:Sentence_Break=SContinue:]
- `…` U+2026：Sentence_Break=Other，Sentence_Terminal=No。出处：https://util.unicode.org/UnicodeJsps/character.jsp?a=2026

规则要点（按规范自己归纳）：
- SB4：换行和段落分隔符之后一律断。
- SB6：句点后跟数字不断。
- SB7：「字母 + 句点 + 大写」不断。
- SB8：句点后（跳过 Close 和空格）最终遇到小写字母则不断。
- SB8a：终止符后跟 SContinue 或另一个终止符时不断。
- SB9/SB10：终止符把后面的 Close 和空格吸进本句。
- SB11：在上述序列之后断。

规范自己承认识别不了 "Mr. Jones" 这类缩写，建议按语言定制（CLDR）。

下表的判断由规则推导，没有跑代码：

| 运维文本场景 | UAX #29 默认行为 | 够用？ |
|---|---|---|
| `重启服务。然后检查` | 在 `。` 后断 | 够 |
| `他说：“先备份。”然后` | `。”` 归入前句，在 `”` 后断 | 够（与 HanLP、LTP 一致） |
| `！？` 连用、`。；` | 不在中间断，在末尾断 | 够 |
| `1.5`、`v1.2.3`、`10.0.3.7` | SB6：句点后是数字，不断 | 够 |
| `a.txt`、`nginx.conf`、`conf.d/`、`./run.sh` | SB8：之后出现小写字母，不断 | 够 |
| `Config.Load`、`pkg.Func` | SB7 不断 | 够 |
| `e.g. 使用 docker`、`i.e. The` | 句点后跟 CJK（OLetter）或大写字母时**断** | **不够**，需要缩写白名单 |
| `Dr. Smith` | 断 | 不够（规范已知局限） |
| 行首编号 `1. 安装依赖` | 在 `1.` 后断，`1.` 自成一句 | **不够**，需要行首编号规则 |
| `等待……然后`、`...` 跟中文 | `…` 不是终止符，不断；`...` 是 ATerm，后跟 CJK 时断 | 两种省略号表现不一致，需要统一 |
| 中文正文被硬换行（PDF、Markdown 软换行） | SB4：每个换行都断 | **不够**，必须先合并软换行 |
| 引号里的英文句子嵌在中文句中：`提示 “Done.” 后继续` | 在 `” ` 后断 | 偏切碎，可接受（切片时只当候选断点用） |
| 命令 `cd /opt; ./run.sh && echo ok` | `;` 属于 SContinue，不断 | 够；但 `echo done. Next` 会被断开 |
| 表格行、代码块 | 不适用 | 应由结构层处理，不送入断句器 |

结论：**UAX #29 能当底座**，它已经处理好中文的 `。！？`、闭合引号和小数。需要在它之上加一层裁剪：先合并软换行，再识别保护区，然后删除假断点（缩写、行首编号、保护区内的断点），最后统一省略号的处理。规则清单见 §3.3。

---

## 3. 中文断句的成熟做法

### 3.1 中文 NLP 工具

| 工具 | 断句规则（用自己的话描述） | 许可证 | 出处 |
|---|---|---|---|
| **HanLP** `hanlp/utils/rules.py` 的 `split_sentence` | 分两遍。第一遍在 `。！？` 和 ASCII `?` 后断；如果后面紧跟闭合引号或括号，就把它们并入本句。"......"（6 个点）和 "……"（两个 `…`）也算句末。原有换行保留，空行跳过。第二遍（`best=True`，默认开启）处理英文：`.!?` 后跟空白或行尾才断，先保护 2–3 字母的大写缩写（Mr. Dr.）和单字母点缩写（e.g. U.S.）。**`；` 不断**。小数只是因为 "." 后没有空白才没被断，没有专门处理。没有长度上限 | Apache-2.0（API：https://api.github.com/repos/hankcs/HanLP ） | https://raw.githubusercontent.com/hankcs/HanLP/master/hanlp/utils/rules.py |
| **LTP** `stn_split`（Rust） | `SplitOptions` 有 5 个开关，默认全开：`use_zh`、`use_en`、`bracket_as_entity`、`zh_quote_as_entity`、`en_quote_as_entity`。中文终止符是 `！？。` 和省略号字符；英文是 `?!.`，**两个数字之间的 "." 不断**，没有其它缩写处理。括号和引号用栈跟踪，栈不为空时不断，也就是引号或括号内的句子保持整体；配对不匹配时也会容忍并出栈。连续终止符并入前句。**换行一律断，并清空栈** | GitHub API license 为 null，仓库根目录没有 LICENSE 文件。官网写明高校和个人免费、商业使用收费。**只能参考规则** | https://raw.githubusercontent.com/HIT-SCIR/ltp/main/rust/ltp/src/utils/stnsplit.rs ，https://ltp.ai/docs/quickstart.html |
| **spaCy** `Sentencizer` | 默认 `punct_chars` 共 128 个，覆盖 `。｡！？．` 以及阿拉伯、天城、缅甸等文字的终止符。遇到终止符就打上「可能结束」标记；之后的标点（包括闭合引号）都并入本句；下一个非标点 token 成为新句首。[未核实] spaCy 中文模型默认用依存句法做断句，本次没有读 | MIT（API：https://api.github.com/repos/explosion/spaCy ） | https://raw.githubusercontent.com/explosion/spaCy/master/spacy/pipeline/sentencizer.pyx |
| **jieba** | README 里**没有断句 API**，只有 cut、lcut、tokenize 等 | MIT | https://raw.githubusercontent.com/fxsjy/jieba/master/README.md |
| **pkuseg** | README 里**没有断句**，只有分词和词性标注 | MIT（README："本代码采用MIT许可证"） | https://raw.githubusercontent.com/lancopku/pkuseg-python/master/README.md |

### 3.2 RAG 产品和框架的中文分隔符默认值

| 产品 / 框架 | 默认值 | 出处 |
|---|---|---|
| **RAGFlow**（Chunker 组件文档） | 分隔符默认为 `\n`、`!`、`?`、`;`、`。`、`；`、`！`、`？`；chunk 512 token（范围 1–2048）；overlap 0–30%，默认 0。Title Chunker 支持「层级」模式，把标题路径保留在每个片段里 | https://ragflow.io/docs/configure_chunker_component |
| RAGFlow HTTP API | naive 方法的 `delimiter` 默认 `"\n"`，`chunk_token_num` 默认 256，与组件文档不一致（版本差异） | https://raw.githubusercontent.com/infiniflow/ragflow/main/docs/references/http_api_reference.md （只读了前 100k 字符） |
| RAGFlow 旧版源码（HF 镜像） | `naive_merge` 默认 128 token，delimiter 为换行加 `。；！？`。`BULLET_PATTERN` 分四组：①中文公文体，如「第X编/章/节/条」「（一）」；②阿拉伯数字编号，如 `第N章`、`N.`、`N、`、`N.N` 到 `N.N.N.N`；③中文数字，如 `一、`、`（一）`、`（1）`；④英文，如 PART ONE…、Chapter + 罗马数字、Section N、Article N。表格行在中文里用 `；` 拼接 | https://huggingface.co/spaces/retopara/ragflow/raw/main/rag/nlp/__init__.py （旧提交，Apache-2.0 文件头） |
| **Dify** | `AUTOMATIC_RULES`：分隔符 `\n`、`max_tokens` 500、`chunk_overlap` 50，预处理只开 `remove_extra_spaces`。`FixedRecursiveCharacterTextSplitter` 先按固定分隔符（默认 `\n\n`）切，超长部分再按 `\n\n`、`\n`、`。`、`. `、空格、空串依次递归切。**长度按字符计**（源码摘要和文档 "in characters" 都这么说） | https://raw.githubusercontent.com/langgenius/dify/main/api/models/dataset.py ，https://raw.githubusercontent.com/langgenius/dify/main/api/core/rag/splitter/fixed_text_splitter.py ，https://docs.dify.ai/en/use-dify/knowledge/create-knowledge/chunking-and-cleaning-text.md 。Dify 许可证是附加了条件的 Apache-2.0（https://raw.githubusercontent.com/langgenius/dify/main/LICENSE ），只参考规则 |
| **LangChain** | 默认 `["\n\n","\n"," ",""]`。对无词边界语言，官方建议加 `.`、`,`、U+200B、`，` U+FF0C、`、` U+3001、`．` U+FF0E、`。` U+3002，**不含 `！？`**。详见 `切片-框架与实证.md` §2.2 | https://docs.langchain.com/oss/python/integrations/splitters/recursive_text_splitter |
| **Langchain-Chatchat** `ChineseRecursiveTextSplitter` | 正则分隔符依次为：`\n\n` → `\n` → `。|！|？` → `\.\s|\!\s|\?\s` → `；|;\s` → `，|,\s`。分隔符保留在前一段末尾，片段去掉首尾空白，多个换行压成一个。注意英文句点必须后跟空白才断 | https://huggingface.co/spaces/Zulelee/langchain-chatchat/raw/main/text_splitter/chinese_recursive_text_splitter.py （HF 镜像，非官方仓库）；仓库 API 显示 Apache-2.0：https://api.github.com/repos/chatchat-space/Langchain-Chatchat |

共性：①中文强断点几乎都是 `。！？`（加上 `\n`）；②`；` 大多作为次一级断点（RAGFlow 算强断点，HanLP 不断）；③英文句点普遍要求「后跟空白」才算断点，这一条顺带保护了大多数小数、IP 和文件名；④只有 LTP 做了引号和括号成对保护；⑤除 RAGFlow 的编号模式外，都没有针对运维文本的保护。

### 3.3 可以自己实现的规则清单（只写规则）

**第 0 层：结构先行，不进入断句器的内容**
- 代码块（围栏和缩进代码块）、表格、HTML 块、front matter、单独成行的命令（以 `$ `、`# `、`> ` 提示符开头，或位于代码块内）：交给结构层打包（见 §4、§7）。
- 列表项：每一项是天然的边界。断句只在项内部进行。

**第 1 层：软换行合并（断句之前做）**
- 同一段落内的换行（Markdown 的软换行、PDF 的行尾）先合并。两侧都是 CJK 时不加空格；两侧都是拉丁字母或数字时加一个空格；`-` 加换行再接小写字母时去掉连字符，但不合并行首就是 `-` 或 `--` 的命令参数。
- 空行、Markdown 硬换行（行尾两个空格或 `\`）、编号或列表行首，都视为真实边界，不合并。

**第 2 层：保护区。区内永不断开，先识别再断句**
- 行内代码 `` `...` ``，以及成对的 `「」“”（）【】《》"'`。成对保护以 LTP 为参考：栈深度大于 0 时不断；但单对括号最长只保护 N 字符（例如 300），超出视为失配，忽略保护。
- URL（`scheme://` 起，到空白、全角标点或配对括号外结束）、邮箱、域名（`a.b.c` 且最后一段是字母）。
- 路径：Unix（`/a/b`、`./x`、`../x`、`~/.x`）、Windows（`C:\`、`\\host\share`）、`*.log` 一类通配。
- 数字类：IPv4 及其 `:port`、`/cidr`；IPv6；版本号（`v?\d+(\.\d+)+` 加 `-rc1`、`+build` 后缀）；小数；千分位；时间戳（`12:30:45`、`2024-01-02T03:04:05Z`）；大小（`1.5GB`）。
- 标识符：点分标识符（`pkg.Func`、`a.b.c`、`k8s.io/api`）、`key=value`、`--flag=x`、环境变量 `$HOME`、`${X}`。
- 行内命令片段：同一行里出现 `&&`、`||`、`|`、`;`、`>`、`2>&1` 时，该命令段视为一个整体。`;` 和 `&&` 永远不是断点。

**第 3 层：强断点**
- `。！？｡` 和 ASCII `!?`：后跟空白、CJK、行尾或闭合符号时断。断点放在**吸收完后续闭合符号**（`”’」』）】》)]"'`）**和后续终止符**（`！？` 连用、`?!`）之后。
- ASCII `.` 和全角 `．` 只在同时满足以下条件时才是强断点：①后面是空白加大写字母或 CJK，或者是行尾或段尾；②前一个词不在缩写白名单里（如 `e.g. i.e. etc. vs. cf. al. approx. Mr. Dr. No. Fig. Vol. Inc. Ltd. Jan.…Dec.`）；③前面不是单个大写字母（姓名首字母、`A.`）；④不在保护区内；⑤不是行首编号的一部分。
- `.` 直接跟 CJK（中间没有空格）：按断处理，与 UAX SB11 一致；但如果 `.` 前是数字或标识符字符，并且属于保护区，就不断。

**第 4 层：省略号统一**
- `……`、`…`、`...`、`......`、`。。。` 都不当强断点。只有后面紧跟闭合引号再接新句，或者后面是换行时，才升级为强断点。其它情况当次级断点（与逗号同级）。

**第 5 层：编号和标题（属于「断在前面」类）**
- 行首模式：`1.`、`1)`、`(1)`、`（1）`、`①`、`一、`、`（一）`、`第X章/节/条/部分`、`1.2.3`、`a)`、`A.`、`-`、`*`、`+`、`•`。断点放在编号**之前**；编号之后的 `.` 不算终止符。
- 这些模式同时用于纯文本和 PDF 的「标题或列表识别」，模式表可参照 RAGFlow 的四组。

**第 6 层：次级断点（只在一句超过 token 上限时使用，按优先级）**
- `；`、`;`（命令保护区内不算）→ `：`、`:`（后跟空白或 CJK）→ `，`、`,`、`、` → 省略号 → 空白 → 字素边界（用 uniseg 或 uax29 的 graphemes，绝不切在 UTF-8 字节中间或组合字符中间）。所有层都不得切进保护区；保护区本身超长时，按保护区类型单独处理，例如 URL 和路径整体保留，超长命令按 ` && ` 或 `|` 切。

**第 7 层：断句的用途**
- 断句结果只作为**候选切点和优先级**，交给打包器按 token 预算贪心合并，不要求语言学上精确。过切的代价只是多一个候选点，漏切的代价是被迫退到次级断点。所以规则宁可偏保守地删除假断点。

---

## 4. Markdown 结构

### 4.1 goldmark（项目已在用 v1.8.7）

- **版本**：v1.8.7 发布于 2026-10-30，MIT。模块已有 **v2**，v2.1.16 发布于 2026-11-11。作者说 v2 刻意不兼容，并且 "still in the early stages of release"。出处：https://pkg.go.dev/github.com/yuin/goldmark/ast ，https://pkg.go.dev/github.com/yuin/goldmark/v2 ，https://github.com/yuin/goldmark/releases
- **表格**：开启 GFM 或 Table 扩展后，`extension/ast` 有 `Table`、`TableHeader`、`TableRow`、`TableCell` 四个块节点。`Alignments` 和 `Alignment` 记录对齐方式（Left、Right、Center、None）。另有 `Strikethrough`、`TaskCheckBox`、`Footnote*`、`DefinitionList*`。出处：https://pkg.go.dev/github.com/yuin/goldmark/extension/ast
- **列表**：`List` 有 `Marker`（`-`、`+`、`)`、`.`）、`IsTight`、`Start`，以及 `IsOrdered()`。`ListItem` 有 `Offset`。层级需要沿父链数 `List` 的个数得到，没有现成的「层级」字段。
- **代码块**：`FencedCodeBlock` 有 `Info` 和 `Language(source)`，缩进代码块是 `CodeBlock`。
- **其它块**：`Blockquote`、`Heading.Level`（1–6）、`HTMLBlock`（含 `ClosureLine`）。
- **位置**：块节点的 `Lines()` 返回 `text.Segments`（源码区间）。`Node` 接口有 `Pos()` 和 `SetPos()`，未定义时为 -1；v1 文档没写单位，v2 文档明确是「起始字节偏移」。`Paragraph` 的位置由它的行推出。**没有行号**，行号要自己算：先对源码建一张换行位置索引，再二分查找把字节偏移换成行号。容器节点（List、ListItem、Blockquote、Table）的源码范围，取其后代叶子块的最小 Start 和最大 Stop。[推断] 表格的行区间可由各单元格内联节点的段位置推出，需要实测。
- **注意**：`Text(source)` 在多数节点上已标记 deprecated，文档建议改读 `Lines` 或 `Text.Value`。
- **v2 的差异**（升级前要知道）：`FencedCodeBlock` 并入 `CodeBlock`；新增 `TableBody`；脚注节点重构；`TaskCheckBox` 删除；`Type()` 和 `IsRaw()` 删除。
- 许可证：MIT。LICENSE：https://raw.githubusercontent.com/yuin/goldmark/master/LICENSE
- 结论：**能用，现有能力足够**，表格、列表层级、代码块、引用块和源码区间都拿得到。暂不迁移 v2。

### 4.2 现成的「按 AST 打包」Go 库

**① tmc/langchaingo `textsplitter`**（基本信息见已有笔记 §B）
- 选项：`MarkdownTextSplitter` 支持 `WithCodeBlocks`、`WithReferenceLinks`、`WithHeadingHierarchy`（v0.1.12 起，默认 false）、`WithJoinTableRows`（v0.1.13 起）、`WithSecondSplitter`、`WithLenFunc`。`RecursiveCharacter` 默认分隔符为 `\n\n`、`\n`、空格、空串，默认 chunk 4000、overlap 200。另有基于 tiktoken 模型名的 `TokenSplitter`。v0.1.15 发布于 2026-10-05。出处：https://pkg.go.dev/github.com/tmc/langchaingo/textsplitter
- 行为（源码摘要，来自 https://raw.githubusercontent.com/tmc/langchaingo/main/textsplitter/markdown_splitter.go ）：
  - 解析器用的是 **gitlab.com/golang-commonmark/markdown**，不是 goldmark。该库 BSD-2-Clause，最后一版是 2021-11-10，支持 CommonMark 0.28 和 GFM 表格。出处：https://pkg.go.dev/gitlab.com/golang-commonmark/markdown
  - 标题前缀：每节第一块加标题；开启层级选项后加完整标题路径。摘要提到一个怪癖：列表项段落会清空当前标题，后续片段可能丢失标题前缀。
  - **表格按行输出，每个新片段都重复表头和分隔行**。join 选项关闭时，每行单独成一个片段。
  - **代码块默认整块丢弃**，要开 `WithCodeBlocks` 才保留，保留时作为一个整体加入。
  - 列表按层级缩进 2 个空格重建；引用块递归处理，每段加 `>`。
  - 超长时交给二级切分器（递归字符切分器）。这个切分器不懂表格和代码，**单行或单个代码块超长时会被从中切开**，源码注释自己承认长代码块处理不好。
- 许可证：MIT。LICENSE：https://raw.githubusercontent.com/tmc/langchaingo/main/LICENSE
- 结论：**不建议引入**。它会多出一套 Markdown 解析器和一棵很重的依赖树，默认丢代码块，超长单元会被硬切，中文分隔符也要自己配。「表格每片重复表头」「标题路径前缀」这两条行为值得照着实现。

**② cloudwego/eino-ext 的 document transformer splitter**（Eino 生态，目录下有 html、markdown、recursive、semantic 四种）
- markdown（header.go）：**不用 AST，而是逐行扫描 `#` 前缀**。认识 ``` 和 ~~~ 围栏，围栏内的 `#` 不当作标题。表格和列表没有特殊处理，空行直接丢弃，**没有大小上限**，一个长节就是一个片段。标题按 Headers 映射写入 metadata。
- recursive：默认分隔符 `"\n" "." "?" "!"`，**全是 ASCII，没有任何全角标点**；默认 `LenFunc` 按**字节**计长。分隔符没有一个能切开时，会保留超长片段。
- semantic：嵌入相邻片段（带 BufferSize 窗口），在余弦距离超过分位阈值处切开（默认 0.9），小于 MinChunkSize 的片段并入后一段；默认分隔符和计长方式同 recursive。
- 出处：https://raw.githubusercontent.com/cloudwego/eino-ext/main/components/document/transformer/splitter/markdown/header.go ，https://raw.githubusercontent.com/cloudwego/eino-ext/main/components/document/transformer/splitter/recursive/recursive.go ，https://raw.githubusercontent.com/cloudwego/eino-ext/main/components/document/transformer/splitter/semantic/semantic.go 。API 显示 pushed_at 2026-11-11、836 star：https://api.github.com/repos/cloudwego/eino-ext
- 许可证：Apache-2.0。LICENSE：https://raw.githubusercontent.com/cloudwego/eino-ext/main/LICENSE
- 结论：**不能直接用**。它不理解中文，按字节计长，Markdown 只按标题切。

**③ henomis/lingoose**
- README 写 "LinGoose is no longer under active development"，并引导到继任项目。`textsplitter/` 只有 recursiveTextSplitter。API 显示 pushed_at 2026-03-15。出处：https://github.com/henomis/lingoose ，https://api.github.com/repos/henomis/lingoose/contents/textsplitter
- 许可证：MIT。LICENSE：https://raw.githubusercontent.com/henomis/lingoose/main/LICENSE
- 结论：**不能用**，项目已停止开发。

**④ tsawler/tabula `rag`**（它自己的文档模型，不读 goldmark AST）
- `ChunkerConfig` 默认值：目标 1000、最大 2000、最小 100、overlap 100，**单位都是字符**；`OverlapSentences`、`PreserveListCoherence`、`PreserveTableCoherence`、`IncludeSectionContext`、`SplitOnHeadings`（按 H1–H3 切）、`PreserveParagraphs` 默认都为 true。片段 metadata 带 `SectionPath`、`SectionTitle`、页码范围、表格和列表标志；`EstimatedTokens` 等于字符数除以 4。**表格超长时是否重复表头，文档没写**；断句规则和 CJK 支持也没写。出处：https://pkg.go.dev/github.com/tsawler/tabula/rag （只读了前 100k 字符）
- 结论：可以参考它的配置项。它的模型与 goldmark 不通用，所以不作为 Markdown 切片器。

**小结**：**没有找到基于 goldmark AST、能做到「表格和代码完整，超长时重复表头或按语法切分」的现成 Go 库**。搜索结果里的 gleann、DotNetAge/gorag 未核实。Markdown 打包器需要自己写。

---

## 5. PDF：坐标、字号、字体名

**① ledongthuc/pdf**（项目已在用，rsc.io/pdf 的分叉）
- API：
  - `Page.Content()` 返回 `Text[]` 和 `Rect[]`。`Text` 有 `Font`（字体名）、`FontSize`、`X`、`Y`（原点在左下）、`W`、`S`；`Rect` 是绘制出来的矩形，可用来找表格线。
  - `Page.GetTextByRow()` 和 `GetTextByColumn()`；`Page.Fonts()`、`Font(name)`。
  - `Reader.GetPlainText()`、`GetStyledTexts()`（带字体和位置的段）。
  - **`Reader.Outline()`：书签树（Title 加子节点）**。[未核实] 书签里有没有目标页信息，pkg.go.dev 只列了 Title 和子项。
  - 出处：https://pkg.go.dev/github.com/ledongthuc/pdf
- 实现细节（源码摘要，来自 https://raw.githubusercontent.com/ledongthuc/pdf/master/page.go ）：
  - `Content()` **每个字（rune）输出一个 Text**。X、Y 取自文本渲染矩阵；`FontSize` 是经过 Tm、CTM 和水平缩放之后的**有效字号**，不是 Tf 操作数的原值。
  - 编码处理：`Identity-H` 依赖 ToUnicode CMap；预定义 CJK CMap 里**只特判了 `UniGB-UCS2-H`**，其它 UniGB、UniJIS、UniKS 原样透传字节（会乱码）；没有 ToUnicode 时退回 PDFDocEncoding 逐字节解码。
  - 宽度按字节下标查表，所以**双字节 CID 字体的 W 可能错位**。
  - `GetTextByRow` 按 Y 的整数部分分行。
- 维护：API 显示 pushed_at 2026-10-20、632 star、38 个 open issue。pkg.go.dev 自述 "incomplete"，对加密文件支持弱。出处：https://api.github.com/repos/ledongthuc/pdf
- 许可证：BSD-3-Clause（Copyright 2009 The Go Authors）。LICENSE：https://raw.githubusercontent.com/ledongthuc/pdf/master/LICENSE
- 结论：**能用，信息够做版面恢复**：逐字坐标、有效字号、字体名、矩形和书签都有。中文 PDF 的编码覆盖有缺口，需要用样本库量化乱码率。算间距时用「下一个字的 X」，不要用 W。

**② tsawler/tabula**（纯 Go 文档抽取，PDF 有版面分析）
- 默认构建是 "pure Go with no CGO dependencies"，只有 `-tags ocr` 需要 cgo 和 Tesseract 等库。go.mod 声明 `go 1.18`，requires 有 gosseract/v2、x/image、x/net、x/text。gosseract 只在 ocr tag 下编译，但会出现在模块图里。出处：https://raw.githubusercontent.com/tsawler/tabula/main/go.mod
- PDF 能力：
  - `text.TextFragment` 有 `X`、`Y`、`Width`、`Height`、`FontName`、`FontSize`、`Direction`，**没有粗体、斜体和页码字段**。
  - 根 API 有 `Fragments()`、`Elements()`（阅读顺序）、`Headings()`（H1–H6）、`ExcludeHeadersAndFooters()`（识别跨页重复内容）、`JoinParagraphs()`（行之间**用空格**拼接，中文需要注意）、`ByColumn()`（多栏）、`tables` 子包。
  - `font/` 下有 `cidfont.go` 和 `cmap.go`。**README 完全没提 CJK、ToUnicode 和 Identity-H**。
  - 出处：https://github.com/tsawler/tabula ，https://pkg.go.dev/github.com/tsawler/tabula ，https://pkg.go.dev/github.com/tsawler/tabula/text ，https://raw.githubusercontent.com/tsawler/tabula/main/README.md
- 维护：API 显示 MIT、创建于 2025-11-24、pushed_at 2026-06-29、31 star、3 个 open issue；pkg.go.dev 上是 v1.6.14。单作者，成熟度一般。出处：https://api.github.com/repos/tsawler/tabula
- 许可证：MIT。LICENSE：https://raw.githubusercontent.com/tsawler/tabula/main/LICENSE.md
- 结论：**待核实，值得做 PoC**。如果中文 PDF 抽取正确，「页眉页脚、标题、多栏、表格」这几块可以直接复用，自己不必从零写版面分析。

**③ pdfcpu**
- 官方文档：`extract -m content` 输出的是 "raw page content in PDF syntax"（原始内容流，不是文本）。其它模式只抽图片、字体、页面和元数据。`pkg/api` 里没有文本抽取函数（pkg.go.dev 只读了前 100k 字符）。v0.16.4 发布于 2026-10-27。出处：https://pdfcpu.io/extract/extract ，https://pkg.go.dev/github.com/pdfcpu/pdfcpu/pkg/api
- 许可证：Apache-2.0。LICENSE：https://raw.githubusercontent.com/pdfcpu/pdfcpu/master/LICENSE.txt
- 结论：**不能用于抽文本和坐标**。要用它就得自己写内容流解释器、字体解码和 CMap 处理，不划算。

**④ klippa-app/go-pdfium（webassembly 模式）**
- webassembly 模式通过 wazero 运行 PDFium，"does not require CGO"，wasm 二进制用 `go:embed` 内嵌。速度约为原生 cgo 的一半；非 amd64、arm64 架构下 wazero 退化为解释器，会慢很多。功能列表写有 "text size/color/font information"，并有 "structured text of a page (text, angle, position, size, font information)" 的辅助函数。`requests` 包里有 `FPDFText_GetCharBox`、`FPDFText_GetFontSize`、`FPDFText_GetFontInfo`、`FPDFText_GetFontWeight`。v1.21.4 发布于 2026-10-21。出处：https://github.com/klippa-app/go-pdfium ，https://pkg.go.dev/github.com/klippa-app/go-pdfium/requests
- 许可证：封装层 MIT（LICENSE：https://raw.githubusercontent.com/klippa-app/go-pdfium/main/LICENSE ）；wazero Apache-2.0（LICENSE：https://raw.githubusercontent.com/tetratelabs/wazero/main/LICENSE ）；PDFium 本体 BSD-3-Clause 加 Apache-2.0（LICENSE：https://pdfium.googlesource.com/pdfium/+/refs/heads/main/LICENSE ）。**但 PDFium 的 third_party 里有 freetype、libtiff、lcms、libopenjpeg、agg23、harfbuzz 等**（https://pdfium.googlesource.com/pdfium/+/refs/heads/main/third_party/ ），README 还提到 wasm 里编进了 libjpeg-turbo。这些组件的许可证（如 FreeType 的 FTL、libjpeg 的 IJG）**是否都在白名单内，未逐个核实**；按我们的白名单很可能有不合格项。
- 结论：**待核实（许可证）**。抽取质量上限最高，可作为 ledongthuc 和 tabula 都不行时的后备。

**⑤ 其它**
- sassoftware/pdf-xtract：ledongthuc 的分叉，"extensively refactored"，自报 1000 页文件从约 5 分钟降到 7.5 秒；BSD-3-Clause（pkg.go.dev）；13 个提交、4 star；README 没写 CJK 方面的改进。出处：https://github.com/sassoftware/pdf-xtract ，https://pkg.go.dev/github.com/sassoftware/pdf-xtract 。结论：**待核实**，可以借鉴它的性能修复思路，不建议依赖。
- carlos7ags/folio：Apache-2.0、881 star。`reader.TextSpan` 有坐标、宽高、字体名，会解析 ToUnicode CMap 和 CID 双字节编码，但**要求 Go 1.26+**。出处：https://github.com/carlos7ags/folio ，https://pkg.go.dev/github.com/carlos7ags/folio/reader 。结论：**现在不能用**（我们是 Go 1.24），升级 Go 之后可以再看。
- unidoc/unipdf：README 写 "commercial product and requires a license code to operate"，受 UniDoc EULA 约束。出处：https://github.com/unidoc/unipdf 。结论：**不能用**。
- digitorus/pdf、dslipak/pdf 等 rsc 系分叉：未核实。

---

## 6. Word（可选）

- **tsawler/tabula/docx**（MIT，同 §5②）：`StyleResolver.Resolve` 按样式继承解析出 `IsHeading` 和 `HeadingLevel`（1–9）；列表有 `NumID`、`Level`（0 起）、`Bullet`、`StartAt`；表格有 `ColSpan`（gridSpan）、`RowSpan`（vMerge）、`IsMergedContinuation`、`IsHeader`、嵌套表、列宽；页眉页脚只给文本，并可排除。还有 `ToMarkdown()` 和 `MarkdownWithRAGOptions`。出处：https://pkg.go.dev/github.com/tsawler/tabula/docx 。[未核实] 是否读取段落的 `outlineLvl`。
- fumiama/go-docx：**AGPL-3.0**，不能用。出处：https://github.com/fumiama/go-docx
- gomutex/godocx：MIT，以生成文档为主，README 里打开现有文件的示例是注释掉的，读取能力没有证据。出处：https://github.com/gomutex/godocx 。不建议。
- 结论：继续用自研解析器。可以对照 tabula/docx 补齐这几项：样式 basedOn 继承链、numbering 层级、gridSpan/vMerge 合并单元格、`tblHeader` 标题行。

---

## 7. 结论表

| 库 | 用途 | 许可证 | 纯 Go？ | 结论 |
|---|---|---|---|---|
| sugarme/tokenizer | 加载 bge-m3 `tokenizer.json`（Unigram + Precompiled + Metaspace）做精确计数 | Apache-2.0 | 是 | **待核实**（需与 TEI 或 llama.cpp `/tokenize` 对拍；Replace 正则分支疑似有问题） |
| eliben/go-sentencepiece | SentencePiece `.model` | Apache-2.0 | 是 | 不能用（只支持 BPE） |
| daulet/tokenizers | HF tokenizers 绑定 | MIT | 否（cgo + Rust） | 不能用 |
| gomlx/go-huggingface | 分词器集合 | Apache-2.0（页面标注） | 部分 | 不能用（纯 Go 部分只支持 Gemma BPE，`tokenizer.json` 要走 cgo） |
| vikesh-raj/go-sentencepiece-encoder | Unigram Viterbi | MIT | 是 | 不建议（2021 年后停更，没有 charsmap 和 BYTE） |
| nlpodyssey/cybertron（sentencepiece） | 同上（内嵌代码） | BSD-2（内嵌部分 MIT） | 是 | 不建议（2024-06 后停更，模块重） |
| zerfoo/ztoken | BPE、WordPiece，读 `tokenizer.json` | Apache-2.0（pkg.go.dev） | 是 | 待核实（没有真正的 Unigram 类型） |
| TEI、llama.cpp `/tokenize`，Ollama `prompt_eval_count`，`usage.prompt_tokens` | 精确计数和校准来源 | 服务 | — | 能用（作为校准来源） |
| neurosnap/sentences | 英文 Punkt 断句 | MIT | 是 | 不能用于中文 |
| golang.org/x/text | — | BSD-3 | 是 | 没有句子分段 |
| rivo/uniseg | UAX #29 字素、词、句，UAX #14 | MIT | 是 | 能用 |
| clipperhouse/uax29/v2 `sentences` | UAX #29 句（带字节偏移） | MIT | 是 | **能用（首选底座）** |
| yuin/goldmark v1.8.7 | Markdown AST（表格、列表、代码、引用、源码区间） | MIT | 是 | 能用（已在用） |
| yuin/goldmark/v2 | 新 AST | MIT | 是 | 暂不迁移（早期版本） |
| tmc/langchaingo textsplitter | Markdown 和递归切分 | MIT | 是 | 不建议（解析器不同、依赖重、超长单元会硬切）；行为可参考 |
| cloudwego/eino-ext splitter | markdown、recursive、semantic | Apache-2.0 | 是 | 不能直接用（按 `#` 行扫描；ASCII 分隔符；按字节计长） |
| henomis/lingoose textsplitter | 递归切分 | MIT | 是 | 不能用（已停止开发） |
| tsawler/tabula（pdf、rag、docx） | PDF 坐标和字体、页眉页脚、标题、表格、多栏；docx 结构；RAG 切分 | MIT | 是（OCR tag 除外） | **待核实（中文 PDF 做 PoC）** |
| ledongthuc/pdf | 逐字坐标、有效字号、字体名、矩形、书签 | BSD-3 | 是 | 能用（已在用）；CJK 编码有缺口 |
| pdfcpu | PDF 处理 | Apache-2.0 | 是 | 不能用于抽文本（只能输出原始内容流） |
| klippa-app/go-pdfium（wasm） | PDFium 字符框和字体信息 | MIT + Apache-2.0 + BSD-3 + 第三方组件 | 是（wazero） | 待核实（内嵌第三方组件的许可证） |
| sassoftware/pdf-xtract | ledongthuc 分叉 | BSD-3 | 未声明 | 待核实（项目很小） |
| carlos7ags/folio reader | PDF 读取（ToUnicode、CID） | Apache-2.0 | 未声明 | 不能用（要求 Go 1.26+） |
| unidoc/unipdf | — | 商业 EULA | — | 不能用 |
| fumiama/go-docx | docx | AGPL-3.0 | — | 不能用 |
| gomutex/godocx | docx 生成 | MIT | — | 不建议 |
| HanLP、LTP、spaCy、RAGFlow、Dify、LangChain、Langchain-Chatchat | 断句和分隔符规则参考 | Apache-2.0 / 非标准（LTP）/ MIT / Apache-2.0 / 附条件的 Apache-2.0 / MIT / Apache-2.0 | 否（Python、Rust） | 只参考规则 |

---

## 8. 未找到 / 未核实

- bge-m3 `.model` 的 `model_type` 字段，以及 `tokenizer.json` 的实际 normalizer 结构：本次都没有打开文件读取。
- sugarme/tokenizer 加载 bge-m3 后与 HF 的一致率、速度和内存：没有数据，需要实测。它的 Replace 正则分支是否真有问题：只有源码摘要，待人工复核。
- llama.cpp 用 GGUF 版 bge-m3 时，`/tokenize` 与 HF 结果是否一致：未核实。llama.cpp 的 `/v1/embeddings` 是否返回 usage：未读到。
- rivo/uniseg 句子分段对应的 Unicode 版本，以及 pkg.go.dev 最新版本号：只看到 v0.4.7。
- spaCy 中文模型的断句机制；LTP 的正式许可证文本：都未找到。
- goldmark v1 中 `Pos()` 的单位，以及 Table 节点自身的 `Lines()` 是否为空：需要实测。
- ledongthuc `Outline()` 是否带目标页；tabula 对 CJK 的支持；go-pdfium 内嵌各第三方组件的许可证：都未核实。
- 被 GitHub API 限流后没拿到的数据：pdfcpu 的 pushed_at 和 star 数。

---

## 9. 对我们的含义

**直接用库**
1. **句子边界底座**：clipperhouse/uax29/v2 的 `sentences`（MIT，带字节偏移）。备选是 rivo/uniseg，它已经出现在依赖图里。UAX #29 已经处理好中文 `。！？`、闭合引号吸收、小数和 IP。
2. **Markdown**：继续用 goldmark v1.8.7 的 AST，开启 GFM Table 扩展。表格、列表、代码块、引用块和源码区间都能拿到。行号自己算：换行索引加二分查找。
3. **PDF**：继续用 ledongthuc/pdf，它提供逐字 X/Y、有效字号、字体名、Rect 和书签。同时对 **tsawler/tabula** 做 PoC：用 20 份真实中文运维 PDF 比较抽取文本、标题、页眉页脚和表格。如果中文正确，可以直接复用它的版面分析。
4. **精确 token 计数**：先 PoC **sugarme/tokenizer**（Apache-2.0，纯 Go），用 TEI 或 llama.cpp 的 `/tokenize` 对拍。对拍一致就直接用。
5. **服务端回报**：嵌入调用统一记录 `usage.prompt_tokens`（TEI 的 OpenAI 兼容端点）或 `prompt_eval_count`（Ollama），并开启 `truncate`，用来校准和兜底。

**自己实现（规则和思路）**
1. **Unigram 计数器**（sugarme 对拍不过时的方案，规模约几百行）：
   - 用 `google.golang.org/protobuf`（BSD-3，LICENSE：https://raw.githubusercontent.com/protocolbuffers/protobuf-go/master/LICENSE ）读 `sentencepiece.bpe.model`（约 4.8 MiB）。字段定义可以照 Apache-2.0 的 proto 自行生成。
   - 把 NORMAL 和 USER_DEFINED 两类 piece 建成前缀 trie 或双数组。
   - 归一化先用 NFKC 近似 `nmt_nfkc`，需要更高精度时再解析 `precompiled_charsmap`。然后把空白合并替换为 "▁"，并在开头补一个 "▁"。
   - 用 Viterbi 取最高分路径，未匹配的字符记为 unk 并合并连续 unk，最后加 2 个特殊 token。算法公开（Kudo 2018），不需要参照任何实现代码。
   - 验收标准：与 `/tokenize` 在样本集上完全相等的比例 ≥ 99%，其余条目的误差 ≤ 2 token。
2. **估算器校准**（也可以与精确计数并存）：按「CJK 字、拉丁词、数字串、标点」分类型拟合系数，再加上 P95 误差余量。片段上限同时满足两个约束：嵌入 8192，以及重排的 512 减去 query 长度和余量。
3. **运维断句裁剪层**：按 §3.3 的 0–7 层实现。核心是：先合并软换行，再识别保护区（URL、路径、IP、版本号、标识符、命令、行内代码、成对引号和括号），然后删除假断点（缩写白名单、行首编号、保护区内断点），统一省略号，超长句按次级断点逐级退让。断句结果只作为带优先级的候选切点。
4. **Markdown 打包器**（goldmark AST 上自写）：
   - 标题路径作为每个片段的前缀（参照 RAGFlow 层级模式和 langchaingo 的 HeadingHierarchy）。
   - 段落按句子贪心打包。
   - 列表的引导句与列表项同片。超长列表按顶层项切开，子项跟随父项。
   - **表格按行打包，每个片段都重复表头**（参照 langchaingo 和 Chonkie）；单行超长时按单元格切，并带上列名。
   - **代码块整块保留**，超长时交给 gotreesitter 按函数或语句切，或按空行切，每段都补上语言标记和围栏，绝不让字符切分器切进代码。
   - 引用块递归处理并保留 `>`。每个片段记录源码的起止字节和行号。
5. **PDF 版面恢复**（基于 ledongthuc，或在 tabula 不满足时自写）：
   - 逐字按 Y 聚成行，容差约为字号的 0.3 倍；行内按 X 排序。字间距超过约 0.25 倍字号时，对拉丁字符补空格，CJK 之间不补。间距用下一个字的 X 计算，不用 W（CID 字体的 W 不可靠）。
   - 行距超过中位数的 1.5 倍，或者首行缩进，就分段。
   - **页眉页脚**：取每页顶部和底部 k 行，把数字归一化为 `#` 后统计跨页出现次数；在 ≥50% 的页（或 ≥3 页）上同位置出现的行判为页眉页脚；页码模式（`第 N 页`、`N / M`、`- N -`、`Page N of M`）直接删除。
   - **标题层级**：以按字数加权的众数字号为正文字号；比正文大 15% 以上的字号从大到小映射为 H1–H3。字体名含 Bold、Heavy、Black 或「黑体」，行较短且没有句末标点，或者匹配编号模式（第X章、1.2.3）时，加分。有书签时以书签为准。
   - **跨页续接**：前一页末段不以 `。！？.!?` 结尾，并且下一页首段（去掉页眉之后）不是标题或编号时，合并两段。表格跨页时，如果列数相同且列的 X 位置相近，就续接，并重复表头。
   - 用 Rect 的横竖线辅助识别表格；没有线框的表格，用多行列对齐来判断。
6. **Word**：维持自研解析器，按 §6 补齐样式继承、numbering 层级、合并单元格和标题行重复。

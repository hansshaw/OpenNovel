# 远章回读与中文生成对照实验

## 30 道远章回读题

原创样本《改港旧账》含 40 章短片段。30 道问题分布在第 25 至 40 章落笔前，证据至少早 10 章。每道题固定一个目标章和一条可逐字核对的原句，包含精确线索 ID、人物别名、物件细节和相似干扰线索。最后十章各有一条此前未出现的事实，可探测未来信息混入。书稿和标注由本次开发时编写，尚待独立作者补充或复核。[冻结书稿](../evals/fixtures/harbor-recall/book.json) · [问题与标注](../evals/fixtures/harbor-recall/questions.json)

```sh
go test -v -count=1 -run '^TestFrozenRemoteChapterRecall$' ./internal/tools
```

两臂面对相同章前状态、问题和伏笔 ID，远章窗口都排除最近九章（可取最接近的一章是目标章减十）。基线调用线上远章推荐函数，使用已有的线索台账、人物出场摘要、状态和关系。试验方法先处理明确点名的伏笔，再展开已知人物别名，在合格前文中按中文双字词项及其罕见程度排序。两者最多各取五段，均直接取完整章片段。统计命中时要求提供了标注章的正文且含指定原句。该对照只测「历史章推荐并回读」这一步。[实验实现](../internal/tools/remote_recall_eval_test.go)

输入上限均为 250 个 `cl100k_base` token，问题、线索 ID、章号、分隔符和返回原文均计入。冻结计数使用 `tiktoken==0.12.0`，逐一核对每种相邻片段拼接前后的完整 token ID 序列。普通测试用 SHA-256 将实际文字匹配到冻结计数，仅需 5 KB JSON。安装对应版本的 tiktoken 后可通过 `python3 evals/freeze_recall_tokens.py` 重建，其下载的公开词表由库自带的 SHA-256 校验。其他模型的分词和请求封装可能带来不同的计费数。耗时包括查找及从本地文件组装证据包，排除建样本和核对答案；每题交替调整顺序，每臂重复五次。

| 本地实测 | 现有远章回读 | 显式伏笔、别名与词项 |
| --- | ---: | ---: |
| 原句进入前五条 | 21 / 30 | 30 / 30 |
| 返回的未来章节数 | 0 | 0 |
| 提前出现的已标注未来事实数 | 0 | 0 |
| 30 题实际返回段数 | 41 | 64 |
| 平均实际输入，cl100k_base token | 121.5 | 176.0 |
| 本机单题耗时 p50 / p95 | 23 / 65 微秒 | 191 / 413 微秒 |

试验方法多找回九个问题的原句；平均输入同时增加约 45%，在短篇段落上逐问扫描也更慢。第 13 题从“停航当日傍晚，临河食铺和平日有什么不同”追回第 13 章烧松脂的气味，基线这一题没有返回段落。表中是一次本机运行的耗时，命中、用量及未来信息指标可确定性重放。样本规模有限，测试可继续用独立书稿、新问题和真实供应商 token 核验；本次试验逻辑只在 Go 测试包中运行。

## 同一独白放在第二章或第六章

《末班渡船》两版共用全部六章正文，只移动许舟记得阿岑告知藏处的同一段内心独白。第二章的独白与第四章的首次获知相冲突；放到第六章，第四章恰好提供了消息来源。逐字引文和章号已经封存。测试复用正式编辑器的内容哈希与 UTF-16 定位。[正文与移位定义](../evals/fixtures/last-ferry/book.json) · [核对标注](../evals/fixtures/last-ferry/reference.json)

```sh
go test -v -count=1 -run '^TestShiftedFerryContinuity$' ./internal/eval
```

如需分发，在上述命令末追加 `-args -shifted-ferry-export /absolute/path/to/new-packets`，生成只含正文的 `a.md` 与 `b.md`。给独立评审发两版正文，问题为“许舟何时第一次知道钥匙在哪里？内心独白与第四章是否相容？请给出两处原文”。答案格式与《渡口水尺》相同，判定值为 `consistent` 或 `contradiction`，`sources` 填入两处章号和逐字引文。将该答案传给同一个测试，验证器会统计检出、误报、正确放行及漏报，并分别核对两版证据，漏报或误报都会失败。默认命令成功仅表示基准自检通过。[《渡口水尺》与答案格式](evaluation-system.md#六章悬疑样例渡口水尺)

```sh
go test -v -count=1 -run '^TestShiftedFerryContinuity$' ./internal/eval \
  -args -shifted-ferry-answers /absolute/path/to/answers.json
```

## 真实生成与匿名读稿

用例覆盖悬疑六章《渡口水尺》、玄幻六章的开门代价和知情误解、言情二十四章《白桥照相馆》第二章到第二十三章的照片回收。每次对照使用同一份用例和模型配置，只替换正在研究的一份提示词。配置中固定模型版本、推理强度和单书预算。运行目录会保存配置文件指纹、模型角色、用例 / 内置资源 / 替换后资源的指纹及生成报告。报告中的用量以实际模型回传为准。[三条生成用例](../evals/cases/quality)

下例在玄幻用例上先写两章，停机封存，再将同一份完整书稿和项目状态复制给两个条件续写。每轮轮换先跑哪一臂。首个前缀仅生成一次，两臂各自的增量用量在报告中扣除前缀，`shared_prefix_usage` 记录单独的开篇成本。最终验证各臂前缀原文字节与原件一致。运行前准备只含本次提示词改动的目录，如 `writer.md`；`-timeout` 是整个 Go 测试的时限，`-quality-timeout` 是每次生成的时限。

```sh
go test -v -count=1 -timeout 7h -run '^TestGenerateQualityExperiment$' ./internal/eval \
  -args -ferry-model-config /absolute/path/to/config.jsonc \
  -quality-cases "$PWD/evals/cases/quality/mountain_vow_six_chapters.json" \
  -quality-variant /absolute/path/to/prompt-variant -quality-repeat 2 \
  -quality-prefix-chapters 2 -quality-timeout 60m
```

从第一章对比两种完整生成轨迹时可省略 `-quality-prefix-chapters`。二十四章远距实验改用 `rail_letters_twenty_four_chapters.json`，根据模型速度、预算和重复次数设置足够的时限。生成会使用配置的模型并产生用量；本地基准与下述工具自测无需模型。

读稿包从 Go 评测产物复制实际生成的正文。一组看到的左、右稿在第二组中完全互换；同一位读者只读一组。两组目录仅含匿名稿件与空白选票，`organizer.json` 留给收集方。用相同报告和 seed 可复现左右安排。也可以用 `--report 基线/report.json --compare 试验/report.json` 对齐两个已有的 single 报告，此时由实验组织者核对两份 `experiment.json` 的模型与用例指纹；要声称共同前文时，指定 `--prefix-chapters N` 强制逐章逐字核验，带共享前文的 A/B 报告会自动核验。

```sh
python3 evals/blind_read.py prepare --report /absolute/path/to/report.json \
  --out /absolute/path/to/new-reading-packets --seed 41
```

每位读者填唯一匿名 `reader`，按 `overall`（整体偏好）、`readability`（可读性）、`voice`（人物声音）、`payoff`（兑现）各给 `left`、`right` 或 `tie`。每个版本的 `conflicts` 填已确认的跨章矛盾；每条为两个含 `chapter` 和 `quote` 的对象组成的数组，必须在不同章并逐字可唯一定位。无矛盾时主动填 `[]`。收集方汇总胜负平、每万字的读者确认矛盾数、每章实际输入加输出 token；存在缺失用量时 token 项返回 `null`。字数按章节正文 Unicode 码点统计。每位读者的阅读量与其发现次数一起计入分母及分子；不同读者指出同一问题会各计一次。

```sh
python3 evals/blind_read.py score --key /absolute/path/to/organizer.json \
  /absolute/path/to/reader-one.json /absolute/path/to/reader-two.json
python3 -B -m unittest discover -s evals -p test_blind_read.py
```

本次只核验了冻结原文、两臂选材和脚本化选票处理。真实生成作品、读者偏好、经读者确认的矛盾率及真实模型的每章用量仍待实际实验。

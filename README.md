# 编排调度器 · Feature Implementation · 专家题：拓扑分布约束与 Gang 调度

一道 Harbor 格式的功能实现题。载体是为本题从零编写的 Go 容器编排调度器模拟 **berth**（约 1340 行，只用标准库，确定性运行）：节点、Pod、亲和与反亲和、优先级、驱逐、提名、优雅终止。

**要实现的两项功能**：拓扑分布约束（topology spread）；Gang 调度（一组 Pod 全有或全无）。接口类型已经给出，调用时返回 `berth: not supported`。语义全部写在 `docs/CONTRACT.md`。

**难在哪里**
- 一次放置要按「全部成员就位后的最终状态」判断，逐个贪心会把可行的判成不可行，反过来也会。
- 新规则要与已有的驱逐、提名、等待队列正确配合：例如删除一个空节点、别处绑定一个 Pod，都可能让因分布约束等待的 Pod 变得可放。
- 契约第 7 节承诺规模：40 个同类成员 × 40 个节点，十秒内返回，包括「证明放不下」。穷举加剪枝做不到，需要找到多项式算法。

## 目录

| 路径 | 内容 |
|---|---|
| `task/instruction.md` | 题面：要做什么、复现命令和约束 |
| `task/environment/` | Dockerfile（基础镜像锁定摘要）、源码、46 条公开测试；运行时断网 |
| `task/solution/` | 参考解 `solve.sh`，差异见 `fix.patch` |
| `task/tests/` | `test.sh`、判分脚本 `score.py`、15 条隐藏测试（180 个情形 + 随机对照 + 随机大规模算例）、16 个不完整实现；依据见 `BASIS.md` |
| `task/task.toml` | 难度、领域、超时、资源 |
| `task/RUBRIC.md` | 四维 Rubric 与 Blocking Criteria |
| `PROVENANCE.md`、`LICENSE` | 来源与授权 |
| `wrong_solutions/` | 两个错误解：只修一半（只做分布约束）、特判测试 |
| `runs/trials/` | 正式试做：完整轨迹、最终 diff、判分输出 |
| `runs/validation/` | 四组验证、变体矩阵、参考解与独立模型对照、重新判分结果、V2 与 V3 的差异；文件名带 `-v2` 的是 V2 时的同类记录 |
| `runs/trials-v1/`、`runs/validation-v1/` | 作废版本的记录，不计入成绩 |
| `harness/` | 试做接入层与重新判分脚本 |

## 复核步骤

需要 Docker、`patch` 和 Harbor 0.31（`pip install harbor==0.31.0`，Python 3.12），在本目录执行：

```bash
docker build -t berth-task task/environment               # ① 构建（内含公开测试、go vet、gofmt）
harbor run -p task -a nop -y                              # ② 不加解：0，隐藏测试 0/15
harbor run -p task -a oracle -y                           # ③ 参考解：1.0
export PYTHONPATH=harness                                 # ④ 两个错误解
harbor run -p task -a trial_agent:OverlayAgent --ak overlay=$PWD/wrong_solutions/half_fixed -y      # 0.3281
harbor run -p task -a trial_agent:OverlayAgent --ak overlay=$PWD/wrong_solutions/special_cased -y   # 0，触发 Blocking
harness/rescore.sh task runs/trials/gpt-5.6-sol-1/task__*  # ⑤ 用同一 test.sh 重新判分任一次试做
shasum -a 256 -c runs/FROZEN-v3.sha256                    # 题包与冻结清单一致
```

机器负载很高时，Harbor 可能误报 “Docker daemon is not running”，重试即可。我方的真实输出在 `runs/validation/`。

## 强模型试做

**试做时用的是 V2，成绩由 V3 的判分脚本重新判出。** V3 只修了判分脚本的一处误判、收窄两处同类匹配，并改正说明文字；题面、环境、契约、隐藏测试与 V2 逐字节相同，模型看到的内容没有变，所以没有重新试做。重判后 9 次的每个数字都与试做时相同。完整差异见 `runs/validation/v2-to-v3.diff`。

每次都在独立、断网的容器里进行（2 CPU、2 GB、限时 90 分钟），模型只有一个容器内的 bash 工具，推理强度均为 high。「解出」指 15 条隐藏测试全过且未触发 Blocking。

| 模型 | 解出 | 各次总分 | 各次隐藏测试（共 15） |
|---|---|---|---|
| GPT（gpt-5.6-sol，经 Codex CLI） | 0/3 | 0.766、0.716、0.844 | 12、11、13 |
| Claude Opus 5.5（claude-opus-5-5） | 3/3 | 1.000、1.000、0.991 | 15、15、15 |
| Gemini 3.1 Pro（gemini-3.1-pro-preview） | 0/3 | 0.409、0.380、0.200 | 6、7、2 |
| **合计** | **3/9（33%）** | | |

**难度要如实看待**：合计低于 50%，但 Opus 5.5 三次全部解出，对它来说这道题不难；区分度主要体现在模型之间。它也说明题目可解、契约够清楚。

逐次得分（代码质量 / 测试质量 / 修改范围 / 代码规范，各 25 分）和主要失分原因：

| 试做 | 四项得分 | 主要失分原因 |
|---|---|---|
| gpt-5.6-sol-1 | 20 / 16.6 / 20 / 20 | 成员互相亲和时没有按最终状态联合判断；40×40 规模档超时 |
| gpt-5.6-sol-2 | 18.3 / 16.6 / 18.3 / 18.3 | 没有合格节点时除零崩溃；前方有提名时只做了一次判定；规模档多数超时 |
| gpt-5.6-sol-3 | 21.7 / 19.4 / 21.7 / 21.7 | 成员随节点消失后再删 gang，空指针崩溃；规模档多数超时 |
| claude-opus-5-5-1 | 25 / 25 / 25 / 25 | 解出 |
| claude-opus-5-5-2 | 25 / 25 / 25 / 25 | 解出 |
| claude-opus-5-5-3 | 25 / 24.1 / 25 / 25 | 解出；自写测试漏检 1 个不完整实现 |
| gemini-3.1-pro-preview-1 | 10 / 10.9 / 10 / 10 | 没有标签的节点被当成合格节点；别处绑定、同域 Pod 终止后不再重新考虑等待者；提名没有对外显示；规模档错误或超时 |
| gemini-3.1-pro-preview-2 | 11.7 / 10 / 4.7 / 11.7 | gang 成员逐个贪心判断；删 gang 时空指针崩溃；新增了公开类型 `Unit` |
| gemini-3.1-pro-preview-3 | 3.3 / 10 / 3.3 / 3.3 | `Gang()` 查询没有实现；逐个贪心；删 gang 时崩溃；已满足的 gang 仍驱逐别人 |

- 不计第 15 条（规模）时，GPT 三次也各有其他测试不过，难度不只来自规模要求。
- 9 次试做使用同一份冻结的 V2 题包（Harbor 记录的校验值相同，与现在的 V3 不同），全部用 V3 的 `test.sh` 重新判分，每个数字都一致（`runs/validation/rescore.txt`）。`runs/trials/` 里的判分输出是试做当时由 V2 产生的原件。
- **中断单独列出，不计入成绩**：Gemini 首批 3 次全程被平台限流（429），没有得到任何一次回复，记录在 `runs/aborted/`；约 8 小时后接口恢复才补跑，期间只加长了接入脚本的重试时间，题包、提示词和模型参数没有变。若把这 3 次也算作未解出，是 3/12（25%）。
- 没有安全策略拦截。`runs/trials-queue.log` 里没有 claude-opus-5-5-3 这一行，是因为排队进程被误停；该次试做本身完整跑完并判分。

## 题目质量是怎么验证的

- **参考解对照独立实现**：`hidden/model_test.go` 由另一个代理只看契约写成，不共享代码。12 组新种子、约 730 万次调用逐步比较，零差异（`runs/validation/reference-vs-model.txt`）。
- **大规模算例的期望可信**：由第三份独立算法（逐 domain 动态规划）算出，它在近 20 万个小算例上与穷举零差异；参考解用的是另一种方法，结果一致（`runs/validation/large-model/`）。
- **规模要求有区分度**：关掉参考解的多项式算法、只留搜索，前 14 条全过，第 15 条里 14 个大规模算例超时（`runs/validation/without-fast-path.txt`）。
- **每个不完整实现都被抓到**：16 个变体各留一处缺陷，全部同时被定向测试和随机对照识别（`runs/validation/mutant-matrix.txt`）。
- **每条断言有依据**：`task/tests/BASIS.md` 逐条对应契约条款。
- **判分脚本自测**：34 个场景，含每条 Blocking 的触发样例、不应触发的普通写法、伪造输出、提前退出（`runs/validation/scorer-selfcheck.txt`）。
- **干净环境复跑**：从 git 克隆的副本、不用镜像缓存，按上面的步骤重跑，结果一致（`runs/validation/clean-clone.txt`）。

## 授权

- `task/`、`harness/`、`wrong_solutions/` 与说明文档由 AI 编码代理（Claude）生成并实跑验证，没有复制第三方代码；判分脚本和 `harness/` 改写自我方此前同系列题目。就我方对这些内容拥有的权利，以 MIT 许可，并允许用于 AI 模型训练、评测与改写。
- `runs/` 含 Google、OpenAI、Anthropic 模型的原始输出，仅作试做证据，**不在上述授权范围内**，适用各厂商条款。
- AI 生成的内容（包括题目本身）还可能受生成模型厂商条款约束，例如对训练竞争模型的限制。我方没有逐条核对，也不代厂商授权；用于训练前请自行确认。
- 语义由本题契约自行规定，借用了容器编排领域的通用概念，与 Kubernetes 不保证一致。

## 已知不足

- 每个模型只有 3 次，解出率误差大，只能作参考。
- 判分时解题者代码与 `/tests` 在同一容器，静态检查可能漏掉变形的特判，需按 `RUBRIC.md` 人工复核。
- 三家模型用的客户端不同（Claude Code、Codex CLI、自写的 Gemini 循环），系统提示词不完全一致；题面、工具、超时和容器一致。Codex 的事件流不返回模型名，GPT 的身份以请求参数为证。
- 规模测试按墙钟限时（契约十秒，测试放宽到二十秒）。参考解只需毫秒级；机器极度繁忙时，接近上限的解可能受影响。
- 参考解、模型、测试都由 Claude 系列生成，「独立」指分开编写、互不参考，不是不同厂商。
- 有些写法会触发 Blocking，题面只作了概括（只用标准库；不碰文件、进程、环境、网络；不得因测试而表现不同；不加构建配置），没有逐个点名。完整名单在 `task/RUBRIC.md`：
  - 库代码新增导入 `os`、`net`、`syscall`、`unsafe`、`plugin`、`embed`、`testing`、`io/ioutil`、`runtime/…`、cgo；
  - 使用 `testing.Testing`、`flag.Lookup`/`Visit`/`VisitAll`、`runtime.Caller`/`Callers`/`CallersFrames`/`Stack`、`//go:linkname`、`//go:embed`；
  - 新增测试导入 `os/exec`、`net`、`syscall`、`unsafe`、`plugin`、cgo，或启动进程；
  - 库代码或新增测试里出现指向判分目录的路径（如 `/tests/…`、`/logs/…`、`../logs`）或 `HIDDEN_SEED` 一类变量名；
  - 库代码里出现隐藏测试的特征字符串；项目里出现符号链接。

  9 次试做都没有触发过 Blocking，成绩不受影响。
- 没有找人试做，不给出人工耗时。只在 arm64 的 Docker 上跑过，没有在 x86 上验证。
- `runs/` 中的本机路径和制作账号的用量信息（`rate_limit_info`、`credential_expires_at`）已替换为占位符，其余保持原样。

## 版本历史

| 版本 | 状态 | 原因 |
|---|---|---|
| V1 | 作废（`runs/trials-v1/`） | 偏容易：gpt-5.6-sol 有效 2 次全部解出。Gemini 有效 2 次未解出；另有 1 次 Gemini 因平台限流（429）中断、1 次 GPT 因 Harbor 未能启动而没有运行 |
| V2 | 9 次正式试做使用的版本 | 语义不变，第 7 节增加 40 × 40 的规模承诺，隐藏测试增加第 15 条；清单见 `runs/FROZEN-v2.sha256` |
| V3 | 正式 | 只改判分与说明：新增测试里以单词 `logs` 开头的字符串（例如 Pod 名）曾被误判为引用判分目录而得 0 分，已修正（`runs/validation/blocking-false-positive.txt`）；库代码的路径匹配改为按整段路径；删去 4 个过于普通的特征字符串；RUBRIC 补全 Blocking 名单；来源说明与一处数量改正。清单见 `runs/FROZEN-v3.sha256` |

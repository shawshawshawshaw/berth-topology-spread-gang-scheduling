# 隐藏测试依据表

文件在 `hidden/`：

- `hidden_test.go`：`TestHidden01` 至 `TestHidden13`，定向情形；期望值按契约手工推出并写死。
- `fuzz_test.go`：`TestHidden14`，随机调用序列与模型逐步对照，失败时打印缩短后的调用序列。
- `sizes_test.go`：`TestHidden15Sizes`，第 7 节的规模算例。
- `model_test.go`：朴素模型，逐条直译契约，没有缓存和唤醒机制，每次判断都从头扫描、穷举放置。

穷举模型跑不动第三档规模。那一档的期望值先按契约手工推出（理由写在每个情形上方），再用一份不进题包的大规模模型核对：它和穷举模型只差
“放置选择”一步，改为按 spread domain 做动态规划，状态里直接记录各层的实际最小值与最大值；它先与穷举选择在近 20 万个随机小算例上对照，零差异。

**`model_test.go` 是只凭 `docs/CONTRACT.md` 和 `api.go` 独立写成的，与参考实现不共享任何代码**：编写模型和测试时没有读过参考实现。

共 15 个测试。`TestHidden01` 至 `TestHidden13` 有 159 个情形，每个在独立的 goroutine 里运行（限时 10 秒），一个失败不影响其余，最后汇总报告；
每个情形还会对模型跑一遍，手写期望与模型不一致时报 `model disagrees`。`TestHidden15Sizes` 有 21 个规模情形（每个限时 20 秒，同时最多跑两个），
全部通过后再抽查 200 个随机大规模算例（每例限时 20 秒，累计超过 30 秒即停止抽查，不算失败）。情形只用公开接口。

引文是契约或任务说明的英文原文（换行处按空格对待），由 `check_basis.py` 逐字核对。`instruction.md` 的引文在条款栏里另行标明。

## 按测试

| 测试 | 情形数 | 检查内容 | 契约条款 |
|---|---|---|---|
| TestHidden01 | 12 | 分布约束的计数与最小值：MaxSkew、空 domain、MinDomains、无标签节点、selector 不匹配自身、多条约束 | 5 "The *minimum* is the lowest count of all domains, where a domain without matching pods counts 0."；"If there are fewer domains than `MinDomains`, the minimum is 0."；"`p` is counted only if `Selector` matches it"；1 "A node without the label is in no domain."；"An empty selector matches everything." |
| TestHidden02 | 9 | 合格节点：nodeSelector 决定 domain 和计数，污点与 cordon 不影响 | 5 "The *eligible nodes* are those that have a label with the key `TopologyKey` and match the node selector of `p`."；"Taints and cordons make no difference here: such nodes are eligible as well."；"The *count* of a domain is the number of pods on its **eligible** nodes that `Selector` matches and that count for spread (section 2)." |
| TestHidden03 | 7 | terminating 不计入分布、驱逐后计数、提名 pod 的计入 | 2 "\| terminating \| yes \| **no** \| yes \| yes \| **no** \|"；4 "A placement of the unit is valid only if it is valid in the cluster as it is **and** also valid in the cluster where, in addition, all pods nominated by those units are running on the nodes they are nominated to." |
| TestHidden04 | 11 | 因分布约束等待的 pod 在各种变化后重新考虑 | 4 "So a unit that could be placed never stays pending after `Settle`, whatever the reason was why it had to wait before." |
| TestHidden05 | 11 | gang 全有或全无、完整性、need、队列位置 | 4 "A gang is *complete* while its pending and running members together are at least `MinMember`; an incomplete gang is not considered."；"(for a gang, the creation of the gang counts, not that of its members)"；6 "The *need* of a gang is `MinMember` minus the number of its running members, but at least 1."；"A terminating pod is no longer a member." |
| TestHidden06 | 12 | 成员之间的亲和、反亲和、分布按放置后的最终状态联合判断 | 3 "To judge it, look at the cluster **as it would be with all pods of the placement running on their nodes**."；"it is enough that `n` is in a domain and the selector matches `p` itself"；"Rules 3 to 5 are only about the pods of the placement: pods that are running already stay where they are, even if their own affinity or spread no longer holds." |
| TestHidden07 | 11 | gang 放置的选择：人数最多、逐成员比较、名次只算一次 | 6 "Among the valid placements, those with the most members are preferred."；"the first member for which two placements differ decides, a better-ranked node before a worse one, and any node before staying pending"；4 "The ranking is made once, before anything is placed, for the cluster the placement is looked for in." |
| TestHidden08 | 12 | gang 驱逐：victim 选择、放回次序、不同 grace、只在不足 MinMember 时驱逐 | 4 "Suppose all blocks were gone. If there is no valid placement of `U` then, `U` evicts nothing."；"Each block is put back if there is still a valid placement of `U` with it"；"highest priority first, among equals the one with the oldest pod first"；6 "A gang evicts only while fewer than `MinMember` members are running." |
| TestHidden09 | 13 | gang 作为受害者：core 与 surplus | 6 "the `MinMember` oldest of them (all, if there are no more than that) are one block, the *core*; every other running member is a block of its own."；"Such a member can only be put back if the core of its gang has been put back."；1 "Older and younger always refer to the creation of a pod or gang, not to when a pod was placed." |
| TestHidden10 | 23 | 提名占位、两次判定、结束条件与结束时点 | 4 "It reserves the room against the units behind it"；"a unit is not affected by its own nomination or by those of units behind it"；"It ends for all pods of the unit together, and at once, that is, during the call that causes it, not only at the next `Settle`."；"Changes to a node (`UpdateNode`) do not end a nomination."；"Ranks are not affected by nominations" |
| TestHidden11 | 11 | 错误与先后、失败不留痕、删除与同名重建、查询次序 | 1 "A call that returns an error changes nothing. If several errors apply, `ErrInvalid` comes before `ErrExists`, and `ErrExists` before `ErrNotFound`."；"removes the gang and does to each of its members what `DeletePod` does; the name is free at once"；"Names are ordered as Go compares strings." |
| TestHidden12 | 13 | 等待中的 gang 被各种事件解除 | 4 "As soon as anything has changed, including the end of a nomination, `Settle` starts again from the first unit."；"So a unit that could be placed never stays pending after `Settle`" |
| TestHidden13 | 14 | 旧功能回归、拷贝语义 | 1 "The cluster keeps its own copy of what it is given. A caller that later changes a map or slice it has passed in does not change the cluster."；3 "The pods on `n` together request no more than the CPU of `n` and no more than the memory of `n`."；instruction.md "nothing may change for clusters that do not use the new features" |
| TestHidden14 | 随机 | 9000 条固定序列，另加 300 条 alike 配方序列（4 至 5 节点、至多 5 个只有名字不同的待定成员，多数带两条嵌套分布约束）；每条 60 步，另加建集群的调用，逐步比较错误、`Settle` 事件、`Now`、`Pods`、`Pod`、`Nodes`、`Gang`；`HIDDEN_SEED` 换序列 | 整份契约。开头 "Everything is deterministic: the same calls give the same results."；instruction.md "every statement in it must hold for all sequences of calls" |
| TestHidden15 | 21 | 第 7 节三档规模：前两档 7 个；第三档 14 个（单约束 7 个、两条嵌套约束 7 个）；另有 200 个随机大规模算例，只查放置人数（大规模模型预先算出）和最终状态是否合法 | 7 "Two pending members of a gang are *alike* if they differ in nothing but their names."；"`Settle` returns within ten seconds"；"in clusters of up to 6 nodes and 20 other pods, with gangs of up to 5 pending members of any kind,"；"in clusters of up to 8 nodes and 20 other pods, with gangs of up to 8 pending members that are alike, and"；"in clusters of up to 40 nodes and 80 other pods, with gangs of up to 40 pending members that are alike, provided that each of them has no affinity terms, no anti-affinity term whose selector matches the members themselves, and at most two spread constraints; if there are two, each domain (section 1) of the one topology key lies within a domain of the other key (hosts within zones, for example)."；"This holds for every such cluster, whether there is a valid placement or not, and with all that `Settle` has to do in it: evictions and nominations included." |

## 按情形

情形名即 `hidden_test.go` 中的名称。节号指 `CONTRACT.md`。

| 情形 | 测试 | 一句话 | 节号 |
|---|---|---|---|
| skew one alternates | 01 | MaxSkew 为 1 时在两个 zone 间交替，即使一个节点名次一直靠前 | 4、5 |
| skew two | 01 | domain 可以比最小值多 MaxSkew 个 | 5 |
| empty domain counts zero | 01 | 放不进东西的空 domain 仍按 0 参与最小值 | 5 |
| fewer domains than MinDomains | 01 | domain 少于 MinDomains 时最小值按 0 | 5 |
| node without the key is not eligible | 01 | 没有该标签的节点不能放带此约束的 pod | 5 |
| node without the key is no domain | 01 | 没有该标签的节点不构成计数为 0 的 domain | 1、5 |
| selector not matching the pod itself | 01 | 自身不被 selector 匹配时不计自己 | 5 |
| empty selector counts every pod | 01 | 空 selector 计所有 pod | 1、5 |
| two constraints together | 01 | 多条约束须同时成立 | 3、5 |
| two constraints without a common node | 01 | 没有节点同时满足两条约束则保持 pending | 3、5 |
| counts are per domain | 01 | 计数按 domain 求和，不按节点 | 5 |
| empty label value is a domain | 01 | 标签值为空字符串也是一个 domain | 1 |
| node selector limits the domains | 02 | 只有含合格节点的 domain 参与 | 5 |
| pods on ineligible nodes are not counted | 02 | 同一 domain 里不合格节点上的 pod 不计 | 5 |
| tainted node is still a domain | 02 | 污点不影响合格性 | 5 |
| pods on a tainted node count | 02 | 污点节点上的 pod 计入 | 5 |
| eligibility is per pod | 02 | 合格节点由正在放置的 pod 决定 | 5 |
| MinDomains counts eligible domains only | 02 | MinDomains 与合格 domain 数比较 | 5 |
| no eligible node | 02 | 选中的节点不合格则放不下 | 3、5 |
| all pairs of the node selector | 02 | nodeSelector 的每一对都要匹配 | 1、5 |
| pods on a cordoned node count | 02 | cordon 节点合格，上面的 pod 计入 | 5 |
| terminating pods are not counted | 03 | terminating pod 的标签不计入分布 | 2 |
| terminating pod does not raise the minimum | 03 | terminating pod 也不抬高最小值 | 2、5 |
| terminating pod keeps its resources | 03 | 不计入分布但仍占资源 | 2 |
| victim stops counting at once | 03 | 被驱逐者立即停止计数，驱逐者在它消失前就能运行 | 2、4、5 |
| both judgements with a nominated pod | 03 | 现状和加上提名 pod 两次判定都要成立 | 4 |
| nominated pod counts in its domain | 03 | 提名 pod 使所在 domain 超出 skew | 4、5 |
| members of a deleted gang are not counted | 03 | 删除 gang 后 terminating 成员不计 | 2、6 |
| a matching pod is bound in the other domain | 04 | 别处绑定匹配 pod 后等待者可放 | 4、5 |
| a pod of the same domain starts terminating | 04 | 同 domain 的 pod 开始终止后可放 | 2、4 |
| the node of the empty domain is removed | 04 | 空 domain 的节点被删后可放 | 4、5 |
| a node with a matching pod is removed | 04 | 带匹配 pod 的节点被删后可放 | 1、4 |
| the empty domain is uncordoned | 04 | 空 domain 解除 cordon 后放进去 | 3、4 |
| a node loses its topology label | 04 | 节点去掉拓扑标签后 domain 消失 | 4、5 |
| a new node in the empty domain | 04 | 空 domain 加入可用节点 | 4 |
| a new domain satisfies MinDomains | 04 | 新 domain 使 MinDomains 满足 | 4、5 |
| an unusable third domain does not help yet | 04 | 第三个 domain 空着时最小值仍为 0，解除 cordon 后放入 | 4、5 |
| a node stops matching the node selector | 04 | 节点不再匹配 nodeSelector 后其 domain 不再参与 | 4、5 |
| a terminating pod leaves room in the empty domain | 04 | terminating pod 消失后空 domain 有资源 | 2、4 |
| nothing when the need cannot be met | 05 | 人数达不到 need 则一个都不放 | 6 |
| incomplete gang waits for members | 05 | 不完整的 gang 不考虑，补齐后放置 | 4 |
| incomplete gang holds no one back | 05 | 不完整的 gang 不挡后面的单元 | 4 |
| gang that does not fit holds no one back | 05 | 放不下的 gang 不挡后面的单元 | 4 |
| queue place is the creation of the gang | 05 | 队列位置按 gang 创建时刻 | 4 |
| priority before age | 05 | 优先级先于创建时间 | 4 |
| late members keep the turn of the gang | 05 | 后建的成员仍用 gang 的队列位置 | 4 |
| one more member for a running gang | 05 | 运行中的成员计入完整性并降低 need | 4、6 |
| gang that lost members is incomplete again | 05 | 掉到不足 MinMember 后 pending 成员不考虑 | 4、6 |
| a refill below the need places nothing | 05 | 补员达不到 need 时不放 | 6 |
| terminating member is no member | 05 | terminating 不再是成员 | 6 |
| mutual affinity | 06 | 两个成员相互亲和可一起放 | 3 |
| affinity to a later member | 06 | 亲和目标是后创建的成员，逐个贪心会失败 | 3、6 |
| self affinity needs one domain | 06 | 自亲和成员每个都要同 domain 有伴 | 3 |
| self affinity allows two domains with company | 06 | 两个 domain 各有两人时合法 | 3 |
| members keep each other company | 06 | 旧匹配 pod 够不着时成员互为亲和目标 | 3 |
| anti-affinity needs the first member to yield | 06 | 第一个成员须让出节点 | 3、6 |
| first fit fails but an assignment exists | 06 | 仅资源就能让逐个首次适配失败 | 3、6 |
| spread on the final state | 06 | 分布按最终状态判断，两人同节点 | 3、5、6 |
| a small domain limits the large one | 06 | 小 domain 限制大 domain 可放人数 | 5、6 |
| spread of one member only | 06 | 只判断带约束成员自己的约束 | 3 |
| anti-affinity of a running pod | 06 | 运行中 pod 的反亲和规则约束成员 | 2、3 |
| a member that can never be placed is left out | 06 | 放不下的成员留在 pending | 6 |
| more members beat an older member | 07 | 人数优先于先创建 | 6 |
| first member takes the best node | 07 | 第一个有差异的成员决定 | 6 |
| ranks are not recomputed | 07 | 放置过程中不重排名次 | 4 |
| rank by free CPU | 07 | 按空闲 CPU 排，不按容量 | 4 |
| extra members fill the room | 07 | 超过 MinMember 的成员尽量放 | 6 |
| a middle member is left out | 07 | 跳过中间的大成员可放更多 | 6 |
| older member is preferred among equals | 07 | 同人数时较早成员优先放上 | 6 |
| member order is creation order | 07 | 成员次序按创建，不按名字 | 6 |
| a member made again goes last | 07 | 删后重建的成员排到最后 | 2、6 |
| rest of a running gang as room appears | 07 | need 最小为 1，剩余成员随空位放入 | 6 |
| ties by name and memory ignored | 07 | 同空闲 CPU 按名字，内存不参与排名 | 4 |
| evicts only what is needed | 08 | 按老到新放回，剩下的是 victim | 4 |
| waits under its nomination | 08 | grace 未到时持有提名等待 | 2、4 |
| one victim gone is not enough | 08 | 部分 victim 消失仍放不下则继续等 | 4 |
| higher priority is spared | 08 | 高优先级先放回 | 4 |
| hopeless gang evicts nothing | 08 | 全部移走也放不下则不驱逐 | 4 |
| a running gang does not evict | 08 | 运行成员达到 MinMember 后不驱逐 | 6 |
| a gang short of members evicts for the need | 08 | 不足 MinMember 时按 need 驱逐 | 6 |
| nomination takes as many members as fit | 08 | 提名放置同样取人数最多 | 4、6 |
| nomination ranks without the victims | 08 | 提名时的名次按去掉 victim 的集群计算 | 4 |
| only one of two blockers goes | 08 | 能放回的阻挡者放回，gang 去另一节点 | 4 |
| one member per node needs both victims | 08 | 每节点一人时两个阻挡者都要驱逐 | 3、4 |
| affinity target among the candidates | 08 | 亲和目标在候选里，第 1 步即判定无解 | 4 |
| youngest surplus goes first | 09 | MinMember 个最老成员为 core，其余各自为块 | 6 |
| two surplus members | 09 | 两个 surplus 被驱逐，core 保留 | 6 |
| core out takes the surplus along | 09 | core 放不回则 surplus 一起走 | 6 |
| core is by creation | 09 | core 按创建时间而非绑定时间 | 1、6 |
| fewer than MinMember are all core | 09 | 运行数不超过 MinMember 时全部是 core | 6 |
| next oldest moves into the core | 09 | 删掉 core 成员后次老者补入 | 6 |
| older single pod is spared before a core | 09 | 同优先级下更老的单 pod 先放回 | 4 |
| surplus is ordered by its own age | 09 | surplus 块按自身年龄排序 | 1、4、6 |
| priority before age among blocks | 09 | 块之间优先级先于年龄 | 4 |
| gang without its core is incomplete | 09 | 失去 core 后 gang 不完整，不被考虑 | 4 |
| age of a block is that of its oldest pod | 09 | 块按最老 pod 排序，不按 gang 创建时间 | 4 |
| evicted members leave the gang at once | 09 | 被驱逐成员立即不算成员 | 6 |
| a gang takes the surplus of another | 09 | 高优先级 gang 只拿走低优先级 gang 的 surplus | 4、6 |
| reserves room against units behind | 10 | 提名为本单元预留，后面单元不可占 | 4 |
| does not reserve against units ahead | 10 | 对前面单元无效，之后无处可放则提名结束 | 4 |
| an older unit of equal priority is ahead | 10 | 同优先级更早创建的单元不受影响 | 4 |
| a younger unit of equal priority is behind | 10 | 同优先级后创建的单元受占位限制 | 4 |
| a nominated pod is no affinity target | 10 | 提名 pod 不能让现状中不成立的放置成立 | 4 |
| nominated pod ends the self affinity escape | 10 | 加上提名 pod 后不再是第一个同类 | 3、4 |
| anti-affinity of a nominated pod repels | 10 | 提名 pod 的反亲和规则生效 | 3、4 |
| ranks ignore nominations | 10 | 名次不受提名影响 | 4 |
| all members reserve their room | 10 | gang 的每个被提名成员都在各自节点上占位 | 4、6 |
| ends when a running member is lost | 10 | 运行中的成员被删，gang 不再完整，提名立即结束 | 4 |
| ends when placed elsewhere | 10 | 单元在别处放下，提名结束 | 4 |
| ends when the pod is deleted | 10 | 删掉提名 pod，占位释放 | 4 |
| ends when the node is removed | 10 | 删掉提名节点，提名在该调用内结束 | 4 |
| survives a cordon | 10 | UpdateNode 不结束提名 | 4 |
| ends when the victims are gone and there is no room | 10 | victim 消失且无处可放，考虑该单元时结束 | 4 |
| after it ends the unit evicts anew | 10 | 提名结束后立即重新驱逐 | 4 |
| no second eviction while victims remain | 10 | victim 未消失前不做第二次驱逐 | 4 |
| victims are pods, not names | 10 | 同名新 pod 不是原 victim | 2、4 |
| an incomplete gang loses it | 10 | gang 不完整时提名立即结束 | 4 |
| deleting one member ends it for all | 10 | 删一个提名成员，全体提名立即结束 | 4 |
| placing part of it ends it for all | 10 | 只放下部分提名成员也全部结束 | 4 |
| a new member is not nominated | 10 | 后加的成员不在已有提名里 | 4 |
| a nomination ahead bars a second evictor | 10 | 驱逐判断也要计入前面单元的提名 | 4 |
| CreateGang errors | 11 | 空名、MinMember、重名及错误先后，Gang 查询 | 1 |
| DeleteGang errors | 11 | 空名与不存在 | 1 |
| CreatePod errors around gangs | 11 | 缺 gang、优先级不符、重名的先后，失败不留痕 | 1 |
| DeleteGang ends the members | 11 | 删 gang 对成员等同 DeletePod，名字立即可用 | 1、2 |
| a gang made again starts empty | 11 | 同名重建的 gang 不含旧 terminating pod | 6 |
| deleting a terminating member | 11 | 对 terminating pod 删除无变化，grace 不重置 | 1、2 |
| a gang made again queues anew | 11 | 重建的 gang 按新创建时间排队 | 1、4 |
| separate name spaces | 11 | 节点、gang、pod 名字互不冲突 | 1 |
| counts follow the members | 11 | GangInfo 随绑定、删除、删节点变化 | 1、6 |
| deleting a nominated gang frees the room | 11 | 删掉持有提名的 gang 释放占位 | 4 |
| order of the queries | 11 | Pods 按创建序，Nodes 按字符串序 | 1 |
| a node is added | 12 | 新增节点后 gang 可放 | 4 |
| a node is uncordoned | 12 | 解除 cordon | 3、4 |
| a node gets the label | 12 | 节点标签变化满足 nodeSelector | 3、4 |
| a pod is deleted | 12 | 删 pod 释放资源 | 4 |
| a terminating pod is gone | 12 | terminating pod 到期消失 | 2、4 |
| the affinity target gets bound | 12 | 亲和目标后来被绑定 | 3、4 |
| the anti-affinity target disappears | 12 | terminating 仍排斥，消失后可放 | 2、4 |
| a spread count drops | 12 | 匹配 pod 开始终止使计数下降 | 2、5 |
| an empty domain disappears | 12 | 节点去掉标签使空 domain 消失 | 4、5 |
| a member is replaced by a smaller one | 12 | 换成更小的成员后放得下 | 4、6 |
| the nomination ahead ends | 12 | 前面单元的提名结束 | 4 |
| another unit evicts the blocker | 12 | 前面单元驱逐掉阻挡者后 gang 可放 | 4 |
| a later gang provides the affinity | 12 | 后面的 gang 绑定后前面的 gang 可放 | 3、4 |
| single pods by free CPU and name | 13 | 单 pod 按空闲 CPU 与名字，逐个重新排名 | 4 |
| errors of node calls | 13 | 节点与删除调用的各类错误及先后 | 1 |
| invalid pods | 13 | 各类非法参数返回 ErrInvalid | 1 |
| terminating pods and time | 13 | grace、Advance、Now、名字占用 | 1、2 |
| affinity and the first of its kind | 13 | 自亲和豁免与无匹配时保持 pending | 3 |
| the first of its kind needs a domain | 13 | 豁免仍要求节点处于某个 domain | 3 |
| terminating pods repel but do not attract | 13 | terminating 对亲和不计、对反亲和计 | 2、3 |
| anti-affinity both ways | 13 | 反亲和双向；无标签节点视为满足 | 3 |
| taints, cordons and selectors | 13 | 节点规则 | 3 |
| a single pod evicts as little as it can | 13 | 单 pod 抢占按放回次序只驱逐必要者 | 4 |
| overcommitted node | 13 | 超卖节点保留 pod，连零请求 pod 也不接收 | 1、3 |
| removing a node drops its pods | 13 | 删节点时上面的 pod 立即消失 | 1 |
| copies of nodes | 13 | 节点的 map 和 slice 被拷贝 | 1 |
| copies of pods | 13 | pod 的各层 map 和 slice 被拷贝，含 Affinity 与 Spread | 1 |
| 8 alike members on 8 nodes | 15 | 规模：8 个 alike 成员各占一节点 | 4、6、7 |
| 8 alike members, spread over hosts cannot hold | 15 | 规模：host 分布不可行，须证明放不下 | 5、7 |
| 8 alike members, spread over zones cannot hold | 15 | 规模：zone 分布不可行 | 5、7 |
| 8 alike members, anti-affinity leaves seven nodes | 15 | 规模：反亲和使可用节点只剩 7 个 | 3、7 |
| 8 alike members evict 8 of 20 pods | 15 | 规模：在 20 个候选中驱逐 8 个 | 4、7 |
| 5 different members evict among 20 pods on 6 nodes | 15 | 规模：5 个不同成员带驱逐 | 4、7 |
| 5 different members, four zones only | 15 | 规模：按 zone 反亲和，4 个 zone 放不下 5 人 | 3、7 |
| 40 alike members, two in each of 20 zones | 15 | 40 节点：每 zone 两人，首节点放三人会超员 | 5、6、7 |
| 39 of 40: one small zone caps the others | 15 | 只容 1 人的小 zone 限住其余 zone | 5、7 |
| 40 alike members judged with and without nominated pods | 15 | 现状与加上提名 pod 两套计数同时成立；逐个放一个也放不上 | 4、5、7 |
| 20 of 39 members beside nominated pods | 15 | 两套计数下人数只能是 zone 数的倍数 | 4、5、7 |
| 20 members evict one pod of four in every zone | 15 | 80 个候选中每 zone 驱逐一个最年轻的 | 4、5、7 |
| 33 of 40 with fewer domains than MinDomains | 15 | domain 少于 MinDomains，各 zone 按已有 pod 扣减 | 5、7 |
| running members counted, one short and then all | 15 | 运行成员计入 need 和计数；先差一人，开放节点后全放 | 5、6、7 |
| hosts in zones: one small zone allows 19, not 20 | 15 | host 嵌于 zone：单节点 zone 使上限为 19 | 5、7 |
| zones in regions with different selectors: 38 of 40 | 15 | region 与 zone 嵌套，selector 和 MaxSkew 不同 | 5、7 |
| hosts in zones beside nominated pods | 15 | 两条嵌套约束叠加提名的两次判定 | 4、5、7 |
| hosts in zones: evict 30 of 80 | 15 | 两条嵌套约束下在 80 个候选中驱逐 30 个 | 4、5、7 |
| hosts in zones: hopeless without all 77 candidates | 15 | 不可驱逐的 pod 占住三个 host，全部移走也放不下 | 4、5、7 |
| MinDomains on zones, another selector on hosts: 29 of 40 | 15 | 外层 MinDomains，内层另一 selector 与不同 skew | 5、7 |
| two gangs lose ten surplus members each | 15 | 两个低优先级 gang 各失去 10 个 surplus，core 保留 | 4、6、7 |

## 补充说明

- `TestHidden14` 会把 `Pods`、`Nodes` 返回的切片清零再继续，依据是契约第 1 节 "what a call returns belongs to the caller"。
- `Pod`、`Gang` 查不到时，只比较第二个返回值；第一个返回值契约没有规定，不检查。
- 返回 nil 还是空切片，契约没有规定，不检查。

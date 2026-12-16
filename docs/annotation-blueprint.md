# 周报批注实施蓝图

批注挂在一个受众版本的终版周报上。过期终版仍可处理批注。蓝图覆盖工作台、应用内提案、HTTP API、wrp 和外部 Agent 的 Flow C。

## 已确认的实施约束

### 存储与迁移

- 在冻结基线之后追加迁移并同步 sqlc schema，旧库无需回填批注。以受众版本的内部 id 关联批注。每个受众版本维护单调递增的编号分配，同一事务更新计数器并插入，唯一键为 (受众版本 id, 编号)。编号不复用。
- 批注保存正文、锚点、open/resolved、revision、结构化作者及时间。回复串保存普通回复和追加式系统条目，按稳定序读取。应用内 Agent 普通回复保留来源会话和轮次。
- 删除周报通过现有事务手动级联批注引用索引、回复串、批注及编号计数，并先执行现有采纳记录删除守卫。

### 锚点模型

- Go goldmark 与 SPA remark 共享 Markdown 块语料与规范。块包括标题、段落、列表项、表格行、代码块。规范文本按 NFC、去 U+FEFF、Unicode White_Space 折叠及 trim 的顺序处理。
- 块身份按 UTF-8 的 type、规范文本、occurrence 以 U+001F 分隔后做 FNV-1a 64。标题路径单存。持久化锚点含块身份、块序号、原块规范文本与 exact/prefix/suffix。
- 回找依次尝试唯一身份、同类型原块文本相似度、全文引文、原块序号附近 ±3 块的同类型候选，最后为 lost。同一标题路径下的相同块出现多个候选时，不以 occurrence 单独判定；显式选择的重复块在该标题路径的块序列未变时仍可定位。候选只待确认，不自动落锚。确认候选时同时提交块序号和块身份，也可提交带上下文的源码引文。
- 同类型文本相似度用字符 bigram Dice 系数，同标题路径加 0.15，要求得分至少 0.6 且领先第二候选至少 0.15。表格列边界规范化成空格，浏览器用 DOM 源映射计算选区，不用 Range.toString() 当引文。
- 锚点状态从当前终版派生为 active、moved、ambiguous、edited、lost，不落库。写入前后比较 open 与 resolved 批注。状态变为人工复核项或候选集合发生变化时进入重锚提醒，自动找回和纯位置移动在账本显示。

### 应用内采用

- 系统 Agent 在用户明确要求查看、处理或回复时调用 `report_annotations.list/get`。列表默认查询 open，支持 resolved、锚点状态和分页，每次最多 50 条、4k tokens，同轮最多 3 次。`report_annotations.reply` 追加独立回复，按系统 Agent 的追加写入规则执行。写作时只把目标受众的相关批注作为改稿请求。
- propose_final_report 接受 annotationHandling，按批注 id 保存 expectedRevision，动作允许 resolve、reanchor、resolve_and_reanchor，可带一条回复。采用事务校验 sourceRevision、finalRevision、批注存在性、批注 revision 和动作前提，再写终版及批注副作用。冲突整笔回滚，拒绝没有批注副作用。

## HTTP、wrp 与外部 Agent

资源前缀为 `/api/reports/{id}/variants/{variant}/annotations`。查询及更新按周报、受众和批注号解析。提供 list、show、add、reply、resolve、reopen、re-anchor、delete-reply、delete 和 preview-impact。读动词输出原样 JSON，写动词保留 `✓` 反馈。两种删除使用 `PLAN:` 与 `--confirm`。改变状态或锚点、组合写入和删除校验批注 revision，独立回复可直接追加。`@id` 引用沿用计划项评论的双存储边界，系统条目不解析。

`POST /api/reports/{id}/variants/{variant}/annotations/preview-impact` 接收候选 `content`，也可传 `sourceRevision` 和 `expectedFinalRevision`。响应的 `finalRevision` 是预览时读取的终版版本。预览与 `PUT /api/reports/{id}/final` 均返回 `annotationImpact`。`review` 列出新进入复核或候选位置发生变化的批注，`recovered` 列出自动找回或移动的批注。每项包含批注 `id`、`number`、`revision`、`status`、原 `anchor` 以及回找结果 `before` 和 `after`。

`POST /api/reports/{id}/variants/{variant}/annotations/{number}/re-anchor` 接收 `expectedRevision` 和 `anchor`，可用 `expectedFinalRevision` 校验所评审的终版。提交新锚点时也可传入 `resolve: true` 或随附 `reply`。按位置选取时同时提供 `blockIndex` 和 `blockId`，块内选区用 `start`、`end` 表示规范文本的 Unicode 码点偏移。源码引文可用 `exact`、`prefix`、`suffix` 表示。组合处理推进一次批注 revision，并返回包含操作记录的批注。

Flow C 先展示完整候选终版、逐条处理计划和服务端只读影响预览，用户确认后调用既有 `wrp reports save-final`，传入评审时读取的终版 revision。遇到版本冲突时重新预览并确认。保存成功后按实际回执逐条回写获批动作，重锚须提交保存回执中的 `finalRevision` 作为前提。部分成功保留，超时先回读判断结果。实际回执中新出现的影响交给用户决定，改变动作或重锚目标要重新确认。

## 工作台、施工顺序与验收

文档主区使用统一 Markdown 渲染器，右栏为对齐批注账本和 Review gate。默认只看 open，支持 Prev/Next、J/K/R、Agent 重锚筛选和受影响锚点回执。窄屏使用悬浮按钮和底部 sheet，编辑器提供保存前实时提醒。

施工顺序为迁移和块语料、HTTP 与终版回执、工作台与提案采用、wrp 与两套锁步 skill 文档。验收覆盖 Go httptest、共享块语料差分、真实 wrp 子进程、Playwright 宽窄屏复核、领导版与个人版隔离、revision 冲突整笔回滚、拒绝提案无副作用和 Flow C 部分成功。

## 与既有 ADR 的关系

- [ADR-0048](adr/0048-final-report-revision.md) 为各受众版本的终版补充统一 revision。终版写入递增，批注继续按自身 revision 校验。

- ADR-0008 继续承载应用内提案及用户采用，批注处理在同一个采用事务里提交。
- ADR-0015 的外部 Agent 继续通过 `PUT /api/reports/{id}/final` 保存同等地位的终版。修正 `query_report_list` 对 `accepted_proposal_id` 的硬性筛选，使 current 外部终版可被发现，并保留过期终版的既有列表筛选。
- ADR-0027 的三个协议适配器继续作为传输层，新工具与事务语义落在领域和引擎层。
- ADR-0031 与 ADR-0034 约束 wrp 输出、skill 文档锁步和已安装副本的手动同步。

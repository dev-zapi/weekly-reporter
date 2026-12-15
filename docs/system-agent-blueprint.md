# 系统 Agent 实施蓝图

系统 Agent 是应用内唯一的多轮 Agent 内核。终版写作通过同一内核的周报技能、领域能力和提案评审完成。首版覆盖已确认的七个抽取批次与周报批注消费。批注实体、锚点和外部处理流程见 [周报批注实施蓝图](annotation-blueprint.md)。

## 会话、写作材料与工具执行

- 应用数据库持有 Agent 会话、轮次、结构化消息部件、工具调用与结果、提案、写作材料读取回执和待确认变更。会话可重命名、归档、恢复及删除。被采用记录引用的会话保留来源所需的记录，只可归档。历史记录按轮次与部件顺序追加，更正另起消息。供应商续接标识只用于优化。
- 会话创建时固定发布的基础指令。周报写作由用户和 Agent 按需处理。用户可点名周报技能，Agent 也可调用技能工具，再按周报及受众显式读取原稿、模板、AI 风格和当前 `system_prompts.generate`。读取回执保存此次材料及其版本或不可变引用，原稿内容以读取时的 revision 为事实边界。下次读取可以取得更新后的材料。提案引用本次实际读取的写作材料，服务端校验这些回执来自同一会话且对应目标周报、受众及原稿 revision。
- AI 风格按受众覆盖、模板指定、默认风格的优先顺序解析。用户消息、模板内容和工具数据附来源标记。用户可查看该轮的实际应用指令、写作材料引用及模型参数。
- 技能目录随应用发布。用户点名的技能在首个模型请求前载入，模型可调用技能工具。记录载入方式、标识和可恢复确切正文的不可变版本。工具载入保留配对的调用和结果。跨轮回放技能引用与回执，技能指令随本轮载入生效，写作材料以显式读取回执为依据。
- 各任务共用应用当前选中的模型配置。每轮开始固定供应商、模型、参数与有效档位，记录所选配置以及实际发送的非敏感参数。
- 注册表持有工具名、说明、schema、分级策略与领域操作绑定。每次模型请求计一步。每条用户消息开启一个 Agent 轮次，轮内最多发起 12 次模型请求。周报技能及领域工具沿用同一循环。用完步数后，用户发消息开启下一轮，继续使用同一会话。同批独立只读调用可并行，结果按调用标识恢复消息顺序。写操作和其他有副作用的工具按提交顺序执行。无工具调用、显式结束、停止、错误或达到上限均结束轮次，预算结束时保留进展。每轮最多调用一次终版提案工具，产出提案后仍按通用停止条件收尾。迁移期兼容旧会话的既有停止语义。
- 工具 schema 在同一发布版本的会话中保持稳定。预算按模型窗口减约 16k 输出、工具 schema 实际估算（调研样本约 3.2k）和 4k 估算余量分配。应用保守窗口处理未知模型，输出预留随实际输出上限调整。保留完整存档，确定性压缩较早轮次，保留精确资源、查询、用户要求、状态、决议和写入回执引用。最近完整轮次保留成对调用与结果。仍超限时安全停止当前轮，提示用户从可读进展开启新会话。

## 模型配置

- AI 设置按供应商维护其下的模型条目。temperature 配在模型条目上，允许留空。留空时 adapter 省略字段，由供应商使用默认值。AI 风格保留文字写作要求及既有选用顺序。每条模型配置可以启用模型已验证支持的部分推理强度档位，例如只启用「中」。Agent 输入区按当前模型显示「自动」和已启用的档位，仅有自动时隐藏选择。自动由供应商使用默认值。
- 前端按模型配置显示可选参数，服务端在保存与发请求时按经验证的协议能力校验取值与组合。提交时配置变化导致所选档位失效时，轮次按自动继续，记录请求值与实际发送值并提示用户。未知能力省略相应字段。供应商显式拒绝已发送参数时走原错误路径。
- 迁移把现有 `ai_config` 的协议、地址、凭据和模型映射为当前供应商下的首个模型条目，新增的 temperature 留空，推理强度默认为自动。已有风格的历史 temperature 保留给旧会话记录及迁移兼容，切换后的活跃路径从模型配置取值。一次性 AI 端点和旧单次生成路由沿用原有入口及任务，模型参数也从共享配置取得。旧二进制回退所需字段维持可读，模型配置在切换演练中随库一并验证。
- 核对风格读取、设置页面和两套外部 skill 的契约。活跃风格写入去掉 temperature。外部读取路径继续原样输出 API JSON，API 若在兼容期保留历史字段，该字段只作旧客户端兼容。AI 设置与凭据继续通过现有设置入口管理。

## 领域操作与工具清单

按 `events → tags → plans → collect → templates → prompts → reports` 抽取。HTTP handler 负责认证、编解码、状态码和错误信封，工具负责 schema、来源和分级，两端调用同一领域操作。领域操作持有身份校验、输入约束、事务、删除守卫与结果。Agent 调用身份由服务端从会话与轮次构造，工具参数不能声明作者或提权。批注的 HTTP 与 Agent 入口沿用同一批注领域操作。

粗粒度资源工具接受 `operation`、`params` 和写入用 `reason`。各操作严格校验自己的参数形状。读操作返回领域对象或带分页的列表，写操作返回稳定资源标识、结果或待确认变更标识。写入回执由服务端产生。以下路径均以 `/api` 为前缀。

| 工具与操作 | 输入与结果 | HTTP | wrp |
| --- | --- | --- | --- |
| `events.list/get/heatmap/references` | 日期与过滤、游标，或事件 ID → 分页、事件、热图、引用 | GET `/events`、`/events/{id}`、`/events/heatmap`、`/events/{id}/references` | `events list` |
| `events.create` | 正文、时间及现有字段 → 新手动事件 | POST `/events` | `events create` |
| `events.update/delete` | ID、变更字段 → 更新结果或删除回执 | PUT / DELETE `/events/{id}` | `events update/delete` |
| `tags.list/rename/delete` | 查询，或标签名与新名 → 标签列表、影响范围或删除回执 | GET / DELETE `/tags`、POST `/tags/rename` | `tags list/rename/remove` |
| `plans.list/get/fulfillment` | 周期与范围，或条目 ID → 计划、条目或兑现事件 | GET `/plans`、`/plan-items/{id}`、`/plan-items/{id}/fulfillment` | `plans list` |
| `plans.create/update/delete/defer` | 周期、条目内容及现有标志，或条目 ID 与更新字段 → 条目、删除或顺延回执 | POST `/plan-items`、PUT / DELETE `/plan-items/{id}`、POST `/plan-items/{id}/defer` | `plans add/update/delete/defer` |
| `plan_comments.list/reply/delete` | 条目 ID、正文或评论 ID → 评论串或写入回执 | GET / POST `/plan-items/{id}/comments`、DELETE `/plan-items/{id}/comments/{commentId}` | `plans comments list/add/delete` |
| `collect_sources.list/get/lookup/branches/emails/scan_path/scan_repos` | 过滤、源 ID 或现有扫描参数 → 源、分支、匹配、邮箱或扫描结果 | GET `/collect/sources`、`/collect/sources/{id}` 及 `branches`、`emails`、`lookup` 子路由，GET `/collect/scan-path`、POST `/collect/scan-repos` | `sources list/show/lookup/emails` |
| `collect_sources.create/batch_add/update/enable/disable/delete/bulk_delete/bulk_update_scope` | 源配置或 ID 集合与变更字段 → 源或批量回执 | POST `/collect/sources`、`/collect/batch-add-sources`、`/collect/sources/bulk-delete`、`/collect/sources/bulk-update-scope`，PUT / PATCH / DELETE `/collect/sources/{id}` | `sources create/update/enable/delete`，其中 `enable --off` 停用 |
| `collect_sources.sync` | 显式源与范围 → 执行进度、按源分支的完成与失败回执 | POST `/collect/git-local/fetch`、`/collect/git-remote/sync` | `sources sync` |
| `templates.list/get/render/create/clone/update/delete` | 模板 ID、正文与风格或克隆参数 → 模板、渲染或写入回执 | GET / POST `/templates`、GET / PUT / DELETE `/templates/{id}`、POST `/templates/clone`、GET `/templates/{id}/render` | `templates list/show/create/clone/update/delete` |
| `ai_styles.list/get/create/update/delete/set_default` | 风格 ID 或 key、文字写作要求 → 风格或写入回执 | GET / POST `/prompts/styles`、GET / PUT / PATCH / DELETE `/prompts/styles/{id}` | `styles list/show` |
| `system_prompts.list/update` | 指令用途与新正文 → 指令清单或更新回执 | GET / PUT `/prompts/system` | — |
| `reports.list/search/get/preview/create/update/delete/regenerate_source` | 过滤、报告 ID 与显式受众，或现有原稿参数 → 周报、预览或写入回执 | GET / POST `/reports`、GET `/reports/search`、GET / PUT / DELETE `/reports/{id}`、POST `/reports/preview`、`/reports/{id}/regenerate-source` | `reports list/show/preview/create/regenerate-source/delete` |
| `reports.read_writing_inputs` | 周报 ID、受众及可选模板或风格选择 → 原稿正文与 revision、解析后的模板和风格、当前生成指令及读取回执 ID | 复用周报、模板和提示词领域读取操作 | — |
| `report_annotations.list/get/reply` | 周报 ID、受众及批注号、过滤或正文 → 账本、批注或回复回执 | 批注蓝图的 list、show、reply | `annotations list/show/reply` |
| `query_report_list/query_report_content` | 历史终版搜索及分页，或周报、写作受众、查询与上下文限制 → 同受众终版或受限摘录 | 复用周报领域查询 | — |
| `propose_final_report` | 周报 ID、受众、写作材料读取回执、完整 Markdown、摘要与可选 `annotationHandling` → 本轮唯一候选提案及评审入口 | 用户评审后调用 Agent 提案采用入口 | — |
| `agent_sessions.list/get` | 会话标识与过滤 → 会话头或授权的会话记录 | Agent 会话查询入口 | — |
| `pending_changes.list/get` | 当前会话与待确认变更标识 → 状态、受控差异、版本和回执 | Agent 会话的待确认变更入口 | — |
| `skills.list/load` | 内置技能标识 → 可用技能元数据或当前轮载入回执 | 内核操作 | — |

`query_report_list` 按同受众、`final_status = current` 与非空内容发现所有当前终版，保留 stale / legacy 显式筛选。系统 Agent 通过候选提案写终版，由用户采用。浏览器和外部 Agent 的直接终版保存仍通过 `PUT /api/reports/{id}/final`，后者由 `wrp reports save-final` 调用。浏览器维护会话生命周期并执行确认、采用及撤销。代码片段保留现有 HTTP 入口，三类一次性 AI 端点和旧单次生成路由沿用现有产品边界。PAT 管理、AI 配置和密钥、审计及导出保留在现有入口。采集源工具结果沿用凭据遮罩，领域调用按服务端凭据引用使用已保存的密钥。模型上下文、差异和回执均只接收脱敏数据。需要提供新采集凭据时，从既有采集源表单录入，工具只使用保存后的源标识。

按操作分级，列表、查询、预览及扫描为只读。即时追加包括手动事件新增、计划条目新增、计划项评论和独立批注回复。纯新增周报和采集源计入追加配额。发现操作会合并或改写已有资源时，按领域预览升级为待确认。覆盖原稿、修改采集作用范围、已有对象更新、删除、顺延、发起同步及设置默认风格进入待确认变更。模板及 AI 风格的创建和更新、模板克隆及系统提示词更新同样需要确认。服务端按实际新增业务记录计数，批量新增先核对预计写入数，再在事务内按真实新增数约束配额。已消耗配额随轮次持久化。可追溯地依赖不可信工具数据的写入升级到待确认。工具结果标记由运行时生成，关联到实际调用。写操作的来源识别由服务端对读取回执和参数执行，模型声明只能补充来源，不能降低已识别的风险级别。

普通追加每轮最多 5 条，每会话同时待确认最多 20 条。额度超过时返回结构化错误。变更记录含规范操作和参数、原因、来源、目标、前置版本、变更前快照及受控差异。相同确认或撤销重试返回已有回执。单项与批量数据库确认在事务内重查目标版本与领域前提，任一冲突拒绝整笔事务。有可靠 revision 时直接复用，其他资源按稳定顺序规范化实际影响的字段和关联集合，保存带算法版本的快照摘要，并在同一执行事务内复核。批量涉及同一目标时按预览顺序校验并执行，重叠操作的前提不满足即回滚。放弃只更新变更状态。撤销重新验证创建者、会话、轮次、记录是否仍为新建时的内容及后续引用，删除失败时保留回执和原记录。

一次同步可覆盖多个采集源或分支，整个显示范围由一次独立的「确认同步」授权。用户确认后在原会话开启执行轮，遵循会话单轮互斥。普通数据库变更可原子批量确认，同步使用单独确认。执行轮复用 NDJSON 上报开始、分支进度、错误及部分成功回执，并支持停止。启动及重试时先检查同一确认的回执；有部分结果时使用来源检查点和分支回执判断余下范围。

## HTTP、存储与流式恢复

Agent 工作区使用 `/api/agent/sessions`。列表和单项读取返回会话头及分页记录，创建返回会话标识与版本，PATCH 更新名称或归档状态，DELETE 执行删除守卫。以下路径相对于单个会话。

| 操作 | 路径 | 契约 |
| --- | --- | --- |
| 发送与读取轮次 | POST `/turns`、GET `/turns/{turnId}` | 提交消息、技能、推理强度和幂等字段，响应 NDJSON。读取可恢复持久化消息、工具回执和运行状态。 |
| 停止 | POST `/turns/{turnId}/stop` | 请求取消在途模型调用或可取消工具。已提交副作用保留，重复请求返回当前状态。 |
| 待确认变更 | GET `/pending-changes`、POST `/pending-changes/confirm`、POST `/pending-changes/{changeId}/discard` | 列表返回差异和版本。确认携带一项或多项标识及其预期版本，返回持久回执。同步确认只接受单条，返回执行轮的 NDJSON。 |
| 撤销追加 | POST `/write-receipts/{receiptId}/undo` | 按回执重查删除前提，返回撤销记录或冲突。 |
| 提案评审 | GET `/proposals/{proposalId}`、POST `/proposals/{proposalId}/accept`、POST `/proposals/{proposalId}/reject` | 读取可渲染候选、差异基线和批注影响，写入动作返回采用或拒绝回执。 |

应用内浏览器用户提交确认、放弃、撤销、采用和拒绝。外部 PAT 客户端继续走既有领域 API。提案和待确认操作以服务器保存的参数为准，用户确认请求提供目标标识和前置版本。

新迁移追加到冻结基线之后并同步 sqlc schema。Agent 表与 `generation_*` 并存。会话序号和版本在同一写事务分配，数据库保证每会话同一时刻只有一个运行中的轮次。提交携带 `expectedSessionVersion` 与 `clientSubmissionId`。同一标识同一载荷返回已有轮次，客户端从持久化读取入口继续。复用标识改载荷、版本冲突或另有轮次运行时返回 409。归档和删除要求轮次结束。运行中的待确认及工具执行状态与操作回执持久化，重试先查结果。服务非正常退出后，回收无运行者的轮次，保留已提交副作用和已接收消息，再由用户决定继续。

沿用 `start`、`working`、`reasoning-delta`、`text-delta`、`tool-input-delta`、`tool-call`、`tool-result`、`proposal`、`finish`、`error` 的字段含义。通用入口按需追加结束原因、进度、变更与回执事件。读者逐行解析并忽略未知事件。终止或断开时持久化收尾、已收文本和操作回执，连接恢复时从轮次读接口重建。OpenAI Responses 和 Anthropic 保留各自工具消息的顺序，兼容路径维持 `/chat/completions` 和 scripted-AI marker 的消息及步进契约。兼容代理拒绝供应商续接时使用本地记录回放。

## 周报与批注

周报工作台以原稿、终版、受众切换和提案评审为核心。Dock 或主工作区中的周报关联入口可以返回同一 Agent 会话。提案保存会话、轮次、周报、受众版本及原稿 revision。评审响应返回当前受众终版的 `finalRevision`，采用请求携带 `expectedFinalRevision`。采用事务校验目标受众、原稿 revision、终版 revision、批注 revision 与动作前提，再写入终版、来源、评审记录与批注影响，提交后异步触发既有评分。版本冲突返回 409，由界面重新加载差异与批注影响，再由用户确认。拒绝只更新提案评审结果。

终版 revision 按周报和受众独立单调递增。新增迁移为无终版的受众初始化为 0，已有终版（含 legacy 个人版）初始化为 1。各入口统一经周报领域操作处理，在同一事务内对每次成功的终版写入递增一次。覆盖浏览器手动保存、PAT 直接保存、提案采用、旧写入兼容路径及原稿重生成导致终版状态变化。只更新评分或批注的事务使用各自数据，保持终版 revision。浏览器新界面与更新后的 Flow C 通过周报读取结果取得 `finalRevision`，并在写入时传入 `expectedFinalRevision`。直接保存接受可选前置版本，兼容未升级的 HTTP 和 wrp 调用者，这些写入同样递增 revision。

为新提案新增独立的来源引用，保留旧 `accepted_proposal_id` 的历史含义。每次采用原子更新当前来源，保留已经产生的旧采用历史。直接编辑终版、读取来源和删除守卫须识别两类来源，在同一事务内按来源校验并记录。新外部终版仍可没有应用内提案来源。

Agent 只在用户明确要求查看、处理或回复时查询批注。列表默认 open，支持状态、锚点和分页，每次最多 50 条、4k tokens，每轮最多三次。独立回复计入即时追加配额。resolve、reanchor、resolve_and_reanchor 及随动作附加的一条回复随 `annotationHandling` 保存，在采用事务内生效。采用前预告 `annotationImpact`，采用后展示实际回执。冲突阻止采用并整体回滚，未声明处理的批注保留原状态，受影响锚点进入复核队列。完整交互见批注蓝图。

## 工作区与 Dock

系统菜单打开同标签页的 Agent 主工作区。默认注册全部边界内的系统能力，输入区提供按需技能和经验证的模型档位。右栏按轮次展示可展开读取、待确认差异、逐条与批量操作、已执行回执与可用撤销、关联周报。窄屏将操作区放到对话下方。

时间线与周报显示可折叠 Dock，不影响来源页面。首次提交分配或续接 Agent 会话。打开主工作区时沿用同一会话和未发送草稿，隐藏 Dock，保留回到来源页的入口。通过关联周报查看提案和批注后，可返回原会话。切换退役旧内嵌聊天，已采用的旧终版仍能查看来源记录。

## 分批施工与验收

1. **领域操作层**。按七域串行，保留 HTTP 路由和 wrp 外部边界。每批先过原 Go httptest，再用同一操作覆盖 HTTP 与工具的输入校验、事务与回执。reports 批追加批注依赖和 current 历史终版发现修正。
2. **增量内核与存储**。追加迁移、Agent 记录、registry、协议适配和模型参数。用全新库和有新旧周报样本的既有库演练迁移，验证中断、重试、单轮互斥、归档和直接保存。旧链路仍用同一组契约测试，生产入口到切换时替换。
3. **工作区与用户写入动作**。接入待确认变更、撤销、提案评审、批注原子采用，完成主工作区与 Dock。通过 Playwright 比较宽窄屏操作区、焦点和草稿恢复，验证从时间线或周报进入、继续会话、来源跳转、终止和恢复。
4. **切换与验收**。演练旧会话退役、旧已采用提案只读留存、当前终版来源查看和删除保护。验证直接保存和新提案采用分别命中正确来源。切换验证全量 scripted-AI 回归、三协议 replay/参数发送与降级、权限、配额、冲突整批回滚、追加撤销保护、断线部分成功、跨受众写作材料与外部 wrp/Flow C。

完成新旧库和切换回退演练后，再启用新入口与提案采用，停用旧内嵌聊天和旧提案采用。旧会话、未采用提案及已采用提案留存在原表，不迁移。未采用旧提案不再进入产品评审。首次采用新来源前是切回旧二进制的边界，切回前核对新写入的共享数据和已完成的待确认操作，保留附加表及新会话记录。首次采用新来源后向前修复，避免旧二进制漏记来源或绕过删除守卫。若回退期间发生旧版写入，再次切换前统一失效旧评审基线并推进 revision，强制重新读取待评审终版。

专项用例覆盖所有终版写入口递增 revision、跨受众独立计数、旧 PAT 保存兼容、旧库和回退再切换、并发采用与直接保存只有符合版本前提的事务提交、批注冲突整笔回滚、拒绝无批注副作用，以及 stale / legacy 和历史外部 current 终版查询。三种协议验证 temperature 未填时字段省略、显式 0 值保留、只开放单一推理强度、配置失效回退及旧风格温度不进入模型请求。会话覆盖同会话更新模板后读到新写作材料、技能确切版本恢复、历史压缩和同会话续轮。Anthropic 固定 API 版本的 effort、Responses 实际工具上限以及缓存规则均需在施工时验证，能力在实测前保持未知，协议测试使用既有兼容路径。

## 与既有 ADR 的关系

- [ADR-0008](adr/0008-persistent-streaming-final-generation-sessions.md) 的应用持有会话、流式记录、一轮一提案、用户评审及原子采用继续有效。会话级周报绑定由显式材料查询和提案的写作材料引用接替，通用会话新增确定性压缩，旧会话与审计来源保留。
- [ADR-0015](adr/0015-external-agent-peer-final-authoring.md) 的同等终版资格和外部 Agent 自主写作、用户确认后直接保存继续有效。旧的 `accepted_proposal_id` 仅代表旧来源，不能作为 `current` 终版可发现性的门槛。
- [ADR-0027](adr/0027-ai-engine-adapter-port.md) 的三协议传输层、自建循环、兼容 NDJSON 和 scripted-AI marker 继续有效。通用循环及预算接替原周报专用运行模式。流式旧字段与直接保存路径沿用既有契约。
- [ADR-0031](adr/0031-skills-consolidated-into-wrp-client.md) 和 [ADR-0034](adr/0034-wrp-verbatim-json-output.md) 约束外部接口文档锁步、读动词原样 JSON 和错误信封。批注支线新增外部命令，系统 Agent 会话及用户确认操作由应用内工作台消费。

## 决策记录

- [系统 Agent 会话与写作材料](adr/0044-system-agent-sessions.md)
- [共享领域操作](adr/0045-shared-domain-operations.md)
- [系统 Agent 写入确认](adr/0046-system-agent-write-confirmation.md)
- [采样参数归属模型配置](adr/0047-model-parameter-configuration.md)
- [按受众终版 revision 校验采用](adr/0048-final-report-revision.md)

既有评审依据见 [Agent 会话模型与按需能力调用](https://github.com/dev-zapi/weekly-reporter/issues/173)、[工具清单、领域操作层抽取与待确认变更](https://github.com/dev-zapi/weekly-reporter/issues/174)、[系统 Agent 全局入口与工作台](https://github.com/dev-zapi/weekly-reporter/issues/172) 与 [系统 Agent 指令、风格与模型参数契约](https://github.com/dev-zapi/weekly-reporter/issues/178)。本次定稿更新其中有关 6 步周报专用循环的决议，写作材料与模型参数以本蓝图为准。

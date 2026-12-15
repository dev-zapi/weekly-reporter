---
status: accepted
---

# 周报批注按受众独立，应用内处理随提案采用生效

批注属于一个受众版本的当前终版，可以在该终版过期后继续处理。生命周期只有 open 与 resolved，解决、重开与重锚作为不可单独删除的系统条目保存在回复串里。应用内 Agent 通过提案声明处理，采用事务以批注 revision 验证声明动作，并一起保存终版、状态、锚点及回复。浏览器与 PAT 都可以显式重锚，外部 Agent 延续 ADR-0015 的 peer 身份。为使外部终版可在历史查询中发现，`query_report_list` 不再要求 `accepted_proposal_id` 非空，沿用 current 状态筛选。

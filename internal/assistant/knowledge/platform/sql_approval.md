---
id: sql_approval
title: 审核 SQL 工单并核实执行结果
path: /application-databases
keywords: SQL 工单审批 SQL 复核 审核批准 驳回 执行权限 检查通过 跳过 SQL 不确定 账本 重复执行
---
## 操作步骤
1. [list] 在应用数据库核对目标连接。SQL 工单的审核和执行通过接口完成。
2. [page] 指定审核人通过 GET /api/v1/sql-changes/{id} 核对应用、运行、数据库、当前 SQL 和检查结果。
3. [page] 审核人通过 POST /api/v1/sql-changes/{id}/reviews 提交批准或驳回意见。
4. [page] 批准后，执行人核对最新版本和 SQL 摘要，再通过 POST /api/v1/sql-changes/{id}/execute 确认执行。
## 常见问题
- **批准后提示无权限？** 执行人需同时具有 sql_change.execute 和 application_database.execute。重新检查后旧批准不再生效。
- **任务受理后没有结果？** 重新读取工单详情，查看执行状态。排队或运行中不要重复提交。结果不确定时先核对目标库实际变更和执行账本。
- **跳过等于执行成功吗？** 跳过表示本次不执行。只有具备审核和跳过权限的指定审核人才能填写原因后跳过。
## 验证
核对同一工单的修订、审核人、执行记录与最终状态。只有执行成功且目标库符合预期，才能确认本次变更完成。

# 只读成员参与页面草稿 Implementation Plan

> **For agentic workers:** Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task.

**Goal**　允许审阅设置中选定的本页只读成员共同起草，由负责人送审，并在撤权后转交。

**Architecture**　名单随页面审阅设置存储。服务器分别判断正式页编辑、参与草稿和审阅决定。页面、列表、附件和实时协作使用同一套资格规则。

**Tech Stack**　Go、SQLite、浏览器 JavaScript 和 Playwright。

**Spec**　[已批准的设计](../specs/2026-12-13-review-draft-members-design.md)

## Global Constraints

每页一份活动草稿。正式页权限独立，审阅人仍须具有本页编辑权。工作区或空间管理员可将原稿转交给当前有草稿资格的成员。名单从保存起生效。关闭审阅时清空名单。

## Review Focus

- 新字段省略时保留名单，显式空数组清空。
- 以本页有效查看权筛选候选人，同一空间内各页独立。
- 已打开的草稿在移出名单后停止自动保存和接收协作更新。
- 已有待审任务的只读成员即使可以合写也无法批准或退回。
- 同一名单约束用于草稿附件、列表统计、历史、通知和转交接手人。

### Task 1 — 服务端资格、存储和工作流

涉及 `internal/knovia/page_review*.go`、`review_records.go`、`review_overview.go`、`collaboration.go` 和页面权限投影。允许按职责新建 `review_draft_members.go` 和对应测试。

- [x] 在 Go 服务测试中，用有效只读成员创建并合写、提交，检查负责人限制、退回或发布、撤销后的转交、附件和协作访问。覆盖候选、旧客户端保留、关闭清空、角色降级、只读合写者对列表及记录的可见范围。先运行新增测试观察缺少名单时的失败。
- [x] GET review/settings 返回 `draftMembers` 和 `draftMemberCandidates`（成员对象数组）。PUT review 接受可省略的 `draftMemberIds`（ID 数组）。在设置事务中保存并复核独立名单，提交后唤醒相关草稿连接。
- [x] 实现活动草稿参与判断并应用至读取、保存、附件、比较、通知、归档、概览、转交。保证审阅决策的资格独立。服务端 review 状态沿用 `canCreate` 和 `draft` 表达当前用户的创建与打开能力，列表与总数在过滤后计算。
- [x] 运行 `go test -race ./...`，确认通过后按文件提交。

### Task 2 — 页面设置与真实浏览器流程

涉及 `web/page-review.js`、必要的编辑器与页面入口、`tests/document-review.test.js`。沿用 Task 1 的设置字段和状态能力。

- [x] 写浏览器回归场景，验证通过界面指定只读成员、打开共享草稿、创建人送审、移出后停止编辑，以及管理员转交。先运行目标场景观察界面缺少名单时的失败。
- [x] 在审阅设置中增加可访问的「可参与草稿的只读成员」多选。保存两个独立名单，说明草稿资格立即生效。页面入口按服务端返回的能力展示，权限变化和打开中的草稿正确收敛。已有审阅人控件和批准流程保留原有行为。
- [x] 构建内嵌资源，运行 `node --test tests/document-review.test.js` 和相关回归，提交通过的界面与测试。

最后运行前后端回归及 `go vet ./...`，重建本地测试二进制，沿用 `data/permissions-test` 在 `127.0.0.1:8080` 重新启动并验证新界面。

## 验证结果

- `go test -race ./...` 与 `go vet ./...` 通过。回归涵盖草稿写入、附件传输中撤权、成员降权、跨页资格、旧库升级以及首份草稿的正式版署名。
- 前端构建通过。本机 Chrome 运行全部 25 项浏览器回归通过，包括已打开页面上的首次启用、只读成员合写、退回后重提、失权转交和关闭审阅。
- 已备份本地测试数据并更新 `127.0.0.1:8080`。实际服务返回的前端入口与构建文件一致，Chrome 在现有页面打开了两个独立的成员选择区域。数据库快速检查通过，原有 6 个帐号、2 个空间、5 个页面和 1 份草稿均已保留。

# Knovia 页面权限 Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [x]`) syntax for tracking.

**Goal:** 让空间成员通过同一张授权表配置页面默认权限与个人、用户组例外，并在本机测试服务验证。

**Architecture:** 页面级默认和授权增量存入 SQLite，Go 统一计算逐行继承及生效权限。后端在事务中比较变更前后的授权，原生 JavaScript 复用页面权限、空间设置和移动入口展示来源与影响。

**Tech Stack:** Go、SQLite、Vite、Playwright。

**Spec:** [页面权限设计](../specs/2026-12-12-page-permissions-design.md)

## Global Constraints

- 「个人优先，其次用户组，最后默认行」。命中多个组时取最高权限。
- 「子页可单独授权，可见子页直接进入同一棵空间树」。空间成员资格和管理员规则继续生效。
- 已有页面授权的空间经管理员预览并确认后切换。公开链接和移动使用现有受限页面规则。

## Review Focus

- 继承的个人只读优先于本页组编辑，换组、恢复继承和移除空间成员实时生效。
- 直接父页不可见时，子页在树和面包屑中从可见节点开始。
- 旧规则与新规则给同一成员不同权限时，切换前可检查权限差异。
- 影响预览后规则被改动时，需要重新确认。普通编辑者只看到移动提示。
- 协作、历史、附件、搜索和公开链接按生效权限验证。

### Task 1 — 授权计算和页面设置

**Files:** `internal/knovia/schema.sql`、`permission_upgrade.go`、`page_permissions.go`、`page_permissions_test.go`。

- [x] 写测试验证 `TestInheritedPagePermissionRows`，包括 `view` 的个人项覆盖 `edit` 的组项、默认行 `none`、隐藏父页的可见子页恢复继承。
- [x] 运行 `go test ./internal/knovia -run TestInheritedPagePermissionRows` 确认回归被测试覆盖。
- [x] 增加 `spacePermissionLegacy`、`effectivePageRole` 及默认行存储，拓展原页面权限 API 返回 `model`、`defaultRole`、`inheritedDefault`、`inheritedGrants`、授权候选和来源。保留原 `restricted` 与 `grants` 请求。
- [x] 运行 `go test ./internal/knovia -run 'Permission|Attachment|Collaboration'`。

### Task 2 — 影响预览和规则切换

**Files:** `internal/knovia/permission_impact.go`、`permission_impact_test.go`、`server.go`、`pages.go`、`space_admin.go`、`admin.go`。

- [x] 写测试验证遗留空间的规则差异、预览令牌过期、授权预览回滚、跨空间移动的预览访问边界。
- [x] 实现页面授权、空间默认、规则切换和移动的预览端点，使用事务重新验证 UI 传回的预览令牌。预览返回 `changes` 和公开链接影响，普通编辑者只获知范围变化。
- [x] 运行 `go test ./internal/knovia -run 'PermissionImpact|PermissionMigration|Space'`。

### Task 3 — 交互和本机验证

**Files:** `web/main.js`、`web/admin-settings.js`、`web/workspace.css`、授权相关浏览器测试。

- [x] 实现固定默认行、继承来源、逐行恢复和按人查询，接入页面保存、空间设置、规则切换和移动的影响确认。
- [x] 浏览器验证管理员授权小王编辑，小王在顶层看到可编辑明细，父页题名不出现在路径中，并核对管理员视图的真实层级。
- [x] 运行 `npm run build`、`go test -race ./...` 和 `npm test`。
- [x] 用独立数据目录启动 `127.0.0.1:8080` 测试服务，检查会话、页面树和授权接口，记录地址。

### 验证结果

- `go test -race ./...` 与 `go vet ./...` 通过。
- `npm run build` 通过，使用本机 Chrome 的 `npm test` 共 16 项通过。
- 本机服务监听 `127.0.0.1:8080`，使用 `data/permissions-test`。通过实际浏览器验证小王的顶层节点、财务成员的面包屑及管理员授权界面。

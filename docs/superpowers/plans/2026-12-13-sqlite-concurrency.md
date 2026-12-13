# SQLite 多人并发修改方案

> 实施时按复选框执行；可使用 `superpowers:executing-plans` 或 `superpowers:subagent-driven-development`。

**目标** 让一个用户的慢请求不再挡住其他人的保存，让同时编辑设置的人都能保住自己的修改。

**架构** 保留 SQLite WAL 和一条写连接。先缩短事务和文档锁的持有时间，再为纯查询增加独立读连接。文档与附件继续存放在文件系统。

**技术栈** Go、`database/sql`、`modernc.org/sqlite`、原生 JavaScript、Yjs 和 Playwright。

**依据** 16 个账号、576 次混合操作，当前配置全部成功。直接开 4 条可写连接时有 320 次锁相关的 HTTP 500。单写加只读池的原型全部成功，小数据集 P95 与现状相近。[排查范围、数据和代码位置](../../06-sqlite-concurrency.md)

## 分批交付

| 批次 | 内容 | 发布依据 |
| --- | --- | --- |
| 第一批，优先实施 | 固化并发基线；网络收发移出锁；解决评论时复核权限；审阅设置防覆盖 | 能独立解决已复现的问题，在现有单连接配置下验收 |
| 第二批，单独发布 | 区分暂忙和权限变化；纯读取逐步分流；减少重复光标写入 | 对照第一批，独立保存继续成功，读多场景的写连接等待下降 |
| 第三批，按负载选做 | 在线导入与复制分阶段发布；版本附件引用索引和历史清理 | 分别用大文档树、历史版本多的空间验证收益，再决定上线哪项 |

每项使用独立临时数据目录，独立提交。涉及写入的权限检查、版本校验和业务更新必须使用同一写事务。保留页面与草稿的 `revision/epoch`、历史附件下载、审阅轮次、分享授权和数据目录独占。池等待与 SQLite 的 5 秒忙等待分别测量。

**验收重点** 慢客户端尚未完成时另一个用户能保存；老表单不能覆盖新设置；关闭后重新开启能识别上一轮表单；撤权或取消发生在排队期间能阻止过期操作；删除或重启后仍能下载历史版本引用的附件。

## 第一批

### 1. 固化基线，把网络等待移出事务

主要修改 `internal/knovia/page_permissions.go`、`permission_impact.go`、`page_review.go`、`review_records.go`、`external_shares.go`、`share_invitations.go`、`page_links.go`、`pages.go` 和 `files.go`。新建 `internal/knovia/sqlite_concurrency_test.go` 复用现有 HTTP 测试工作区。

- [ ] 写 `TestSlowClientDoesNotBlockSave`。分别在权限更新读请求、草稿或冲突响应写正文、ZIP 已生成待发送处，用通道暂停网络一侧。前两类要求无关页面保存先成功；ZIP 场景要求需要文档独占锁的权限更新先成功。等待上限只用于发现挂起。先在现状确认失败。
- [ ] 页面和空间权限接口先读取有限大小的请求体，再拿锁并在事务中复核权限。正式页、草稿及其 409、审阅记录、分享状态、邀请列表和页面标题读取，把响应准备为普通 Go 值，提交或结束事务并释放文档锁后再写 HTTP。权限预演完成后显式回滚。单页导出先生成内容，ZIP 先生成独立临时文件，再释放文档锁并传输，取消下载也清理临时文件。
- [ ] 在 `pages.go` 将解决或重开评论的当前权限、评论归属和更新放入同一事务；回复时在插入事务中确认父评论仍属于本页。添加 `TestCommentUsesCurrentPermissions`，覆盖读权限仍在但编辑权被收回的成员，以及仍可管理自己评论的作者。
- [ ] 固化 `TestConcurrentWorkspaceOperations`。复用排查中的 16 个账号、6 轮、每轮 6 项操作，检查独立页面修订号、96 条评论和 96 个不同标签。记录各请求耗时及连接池等待；同页同版本的 409 由已有合写测试单独验证。运行 `go test -count=3 ./internal/knovia -run 'SlowClient|ConcurrentWorkspace|CommentUsesCurrentPermissions|ConcurrentDocumentSaves'`，通过后提交。

### 2. 给审阅设置增加并发保护

主要修改 `internal/knovia/page_review.go`、`page_review_actions.go` 和 `web/page-review.js`；扩展 `page_review_test.go`、`tests/document-review.test.js`，同步更新直接调用设置写接口的测试。

- [ ] 写 `TestReviewSettingsConcurrentEdits` 和双浏览器回归。两位管理员同时打开设置，甲增加审阅人，乙更改草稿参与成员，最终两项都保留。再覆盖两人修改同一份名单、手动关闭、发布或放弃后自动关闭、关闭后重新开启、旧库和旧标签页。当前界面仅在启用时选择审阅时长，浏览器用实际可编辑的名单测试。
- [ ] 新增按 `pages.id` 关联的设置版本表，行随页面删除，关闭审阅时保留。设置读取 `GET /api/pages/{id}/review/settings` 增加 `settingsRevision` 和 `settingsGeneration`。旧库缺行按 0 读取。每次有效变更在同一事务内递增修订号，每次从关闭变为启用同时递增代次。“仅本次”的自动关闭与审阅动作一并更新版本。失败的操作回滚全部变化。
- [ ] 启用、保存和确认关闭共用现有 `PUT /api/pages/{id}/review`，提交 `expectedSettingsRevision`，保留现有状态和草稿约束。授权通过后，版本不符返回 409 和可区分的错误码，客户端重新获取有权查看的设置。**兼容取舍**：改变设置的请求缺少版本号时返回 428，提示“请刷新页面后重新打开审阅设置”。新版前后端随同一二进制发布；现有设置原地读取。升级后仍开着的旧标签页需要刷新一次。
- [ ] 前端比较打开时、用户填写和服务端最新的三份值。将“审阅人和批准规则”视为一组，“草稿成员”作为另一组。不同组的修改最多自动合并提交一次；同组冲突保留用户填写内容，展示最新值，允许选用最新值或确认自己的修改。启停和跨代次变更要求重新确认。接口照常复核成员资格；已经开始的审阅按发送时的轮次继续。
- [ ] 运行 `go test ./internal/knovia -run 'Review|Draft'`、`npm run build`、`node --test tests/document-review.test.js`。验证旧页面、草稿和名单在重新启动后可用，提交这一批前后端修改。

## 第二批

### 3. 区分故障、请求取消和权限变化

- [ ] 修改 `internal/knovia/server.go`、`page_permissions.go`、`pages.go` 和 `collaboration.go`。先写 `TestDatabaseFailurePreservesSession`，核对真实会话失效、真正无权访问、数据库暂忙和请求取消各自的处理。编辑器收到暂时失败时应保留本地草稿和编辑意图。
- [ ] 会话读取返回 `(User, error)`，只有缺少有效会话时按匿名处理。将保存和读池首批接口用到的权限查询改为向上传递数据库错误，WebSocket 同步调整。识别驱动的 SQLite 扩展错误码：可恢复的数据库忙返回 503；取消请求结束排队；修订冲突继续返回 409。新增评论、邀请、发布等有副作用的请求不自动重发。以后若为评论增加自动重试，先引入请求标识与事务内去重。
- [ ] 记录分池的 `WaitCount`、`WaitDuration` 增量，保存、导入及权限预演的耗时、接口 P95/P99 和错误码。使用路由模板标记操作，避免记录分享令牌、请求正文和 SQL 参数。运行 `go test ./internal/knovia -run 'DatabaseFailure|Permission|Collaboration'`，验证后提交。

### 4. 只读查询分流，降低光标写频率

- [ ] 在 `server.go` 的启动迁移完成后打开同文件的只读池，使用 `mode=ro`、逐连接 `query_only(1)` 和忙等待。写池上限保持 1。用 2 和 4 条读连接对照测试，先从 2 条上线。启动失败和关闭路径都释放已打开的池，最后释放数据目录锁。
- [ ] 首先只迁会话查询、`document_search.go` 的搜索、`external_shares.go` 的分享标识以及 `collaboration.go` 中不更新位置的协作查询。每次请求中的权限和数据取自同一快照；带保存点的权限预演和所有写事务继续使用写池。涉及读取或删除正文文件的流程按现有文档锁协调，分流这类接口前另测删除交错。
- [ ] 写 `TestReadPoolAllowsConcurrentSave`：占住读快照时，另一账号仍能提交；只读池写入被拒绝；撤权提交后的新请求看不到受限内容。记录混合负载和大空间搜索下的写池等待、保存 P95/P99 和 WAL 文件大小，长读取结束后验证 WAL 检查点能够推进。
- [ ] 对正式页和草稿的光标位置分别去重。`web/editor.js` 保留现有移动节流和保活；后端仅在位置或 epoch 变化、记录缺失或过期时间剩余不超过 6 秒时更新 SQLite，沿用 12 秒有效期。授权和草稿状态每次检查；续期且成员列表未变时避免重复广播，已过期重返时通知同页成员。写 `TestPresenceRenewal` 覆盖静止、移动、断线、重新进入、撤权和草稿切换。
- [ ] 读池与光标各自提交、分别比较。运行 `go test -race ./internal/knovia -run 'ReadPool|Presence|Collaboration|ConcurrentWorkspace'`，并重复第一批混合测试；确认状态正确、写等待减少后再扩大读池使用范围。

## 第三批

### 5. 将导入、复制的大块文件工作移出写事务

- [ ] 在 `internal/knovia/files.go`、`document_store.go` 和 `server_test.go` 增加 `TestBulkPublishWhileSaving`。暂停大批量文件准备时，另一页面应能保存；提交前变更来源、目标父页或权限时，整个批次不得部分可见。
- [ ] 复用现有单调页号和不可变文档版本。短事务预留一批页号，允许取消后留下空号；在同一文件系统的暂存区准备正文、附件、内部链接和索引数据。复制保存源页集合、父子关系、版本、标签、顺序与附件清单，发布时复核清单、目标及全部权限。先保证新文件持久化，再以一个事务发布整棵树。清理只针对本批暂存或已确认未被引用的文件，提交结果未明时交给恢复流程。正式页并发保存落败产生的孤立版本按同一原则处理。
- [ ] 覆盖取消、磁盘失败、提交前后重启、树内链接、附件和历史。运行 `go test ./internal/knovia -run 'BulkPublish|TreeCopy|ZIPImport|ConcurrentDocumentSaves|RestartRecovers'`；比较后台导入期间独立页面保存的 P95/P99，验证后提交。

### 6. 让附件回收按版本查引用

- [ ] 修改 `internal/knovia/document_store.go`、`history.go`、`trash.go`、`space_delete.go` 和版本写入入口。新增按“页面、不可变版本、附件 ID”的引用索引和逐版本的完成记录，区分“零附件”和“尚未索引”。随文档指针一起提交，历史快照复用同一版本的引用；草稿及已归档审阅附件沿用各自的保留规则。
- [ ] 旧版本分小批读取并补齐，重启可续跑。回收事务重新确认候选附件的全部引用；对未覆盖的版本保留现有保守扫描。索引不完整、读取失败或并发变化时保留文件。若评论列表在大库仍慢，单独比较 `comments(page_id,id)` 的查询计划和实际耗时，再决定是否增加索引。
- [ ] 用 `TestPartialAttachmentIndexRetainsHistory` 和现有历史附件、空间删除测试验证正文移除链接、清空回收站、删除空间及回填中断后，历史附件仍可下载。运行 `go test ./internal/knovia -run 'Attachment|Purge|DeleteSpace|Backup'`；确认正确性和清理期间的写等待均达到预期后提交。

## 发布与回退

每批在同一机器、同一数据副本上重复至少 3 轮，分别报告成功数、业务 409、数据库错误、保存 P95/P99 和连接池等待。首批以两个独立操作的完成顺序、防覆盖和内容完整性为验收条件。136 ms 是参考测量值；后续批次以相同负载下的对照决定是否发布。常规回归使用 `go test ./...` 和 `go vet ./...`；涉及界面的批次先构建内嵌前端，再运行对应浏览器用例。

在数据副本上先演练升级和回退，再做停机备份。读池或光标变更可独立撤回；新增设置版本表和附件索引采用增量迁移。若回退到不维护版本号或引用索引的旧二进制，再升级时须使旧设置表单失效并核验索引覆盖。优先保留升级后用户已提交的数据，需要灾难恢复时再使用整套备份。

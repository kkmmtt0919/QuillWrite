# 翎书前端交互打磨验收

本轮按 P0、P1、P2 实施，保留纸色、墨绿、山水和现有功能。改动集中在 `index.html`，浏览器测试使用拦截的模拟接口。账号回归使用临时目录和临时 SQLite 库。

## 逐项结果

| 编号 | 实现情况 | 已执行的验证 |
| --- | --- | --- |
| 01 | 已实现。按对话在页面内存暂存文字、原文、文件、选区、目标和写作方式。切换身份和删除对话清除对应缓存。发送按输入快照清理，重试复用请求标识和已读取附件。 | 500 字、两份附件、同名对话、快速切换与迟到读取、失败重试、目标过期、临时账号切换。 |
| 02 | 已实现。记录消息锚点、偏移和跟随状态，选中或上翻时停止跟随。距底部超过 80px 显示回到最新。 | 长历史中段切换恢复、流式更新保留选区、回到底部及历史节点稳定性。 |
| 03 | 已实现。资料按需展开，计数来自可查看来源。仅提纲时显示提纲入口，保存任务的展开选择。数字引用保留，手机用覆盖面板。 | 无资料首页、仅提纲、多来源、重复引用、当前编号高亮、手机关闭焦点。 |
| 04 | 已实现。草稿替换使用站内确认，行内重命名支持 Enter、Esc 和输入法组词。复制、附件、联网提供状态反馈。热榜区分加载、空、成功和失败。 | 重命名与组词、替换取消、复制回归、附件失败、联网回滚。热榜状态逻辑已更新，真实平台榜单未联机验证。 |
| 05 | 已实现。输入提示按提纲、文章目标、附件、生成、停止、成稿和普通对话状态更新，保留读屏标签。 | 工作台、生成停止、目标切换和附件浏览器回归。 |
| 06 | 已实现。工具行保留附件和联网，贴原文、联网设置放在次级入口，附件说明收进帮助中心的常见问题。输入区从一行增长，约六行后内部滚动。 | 工作台六种视口、粘贴、附件、输入法、发送键偏好及草稿恢复。 |
| 07 | 已实现。等待只显示真实阶段和已读取数量。流式光标在结束、停止和断线时消失。轻量复制入口固定在生成区域。 | 延迟首字、分块、断线重连、停止、重试、失败及聊天 Markdown 回归。 |
| 08 | 已实现。成稿使用宽正文、行距和细线分隔，正文与字数、版本、操作分离。无可靠标题字段时保留原句样式。 | 成稿复制、引用跳转、选段偏移、字体放大和响应式工作台回归。 |
| 09 | 已实现。手机使用单行导航、覆盖式菜单与资料面板。加入短时过渡和减少动态效果支持，触控横屏使用紧凑布局。 | 360、390、430px 及 844×390 横屏模拟，键盘导航、触控模拟和减少动态效果检查。 |
| 10 | 已实现。桌面在选段附近预览，手机使用底部面板。采用时校验版本，原位呈现修改，支持撤销本次修改。 | 重复句、中文、emoji、跨段与引用选区、取消迟到建议、生成与保存失败、重试、撤销。 |
| 11 | 已实现。成稿显示版本和字数差异，按需比较段落并可恢复上一版。首页入场动画只播放一次。 | 新增和删除标记、版本恢复、桌面及手机截图、减少动态效果检查。长文比较采用有界的前后段落匹配。 |

## 运行记录

- `go test ./...` 已通过。使用本地依赖缓存，真实模型和在线基准测试开关关闭。
- `node tests/interaction-polish-browser.cjs` 已通过，覆盖草稿、滚动、资料、选段、版本和菜单，修复菜单定位后连续运行两次通过。
- `node tests/workbench-browser.cjs`、`generation-browser.cjs`、`document-edits-browser.cjs` 已通过。
- `node tests/help-feedback-browser.cjs`、`citations-browser.cjs`、`chat-format-browser.cjs` 已通过。
- `node tests/attachments-browser.cjs`、`attachments-account-browser.cjs`、`message-nodes-browser.cjs`、`latency-browser.cjs` 已通过。账号测试启动本地服务，数据位于临时库。
- `node tests/interaction-screenshots.cjs` 已生成下列截图并检查额外视口。已有截图目录未被覆盖。

## 截图

| 视口 | 首页 | 生成中 | 成稿 |
| --- | --- | --- | --- |
| 1440 | [首页](screenshots/interaction-polish/1440-home.png) | [生成中](screenshots/interaction-polish/1440-generating.png) | [成稿](screenshots/interaction-polish/1440-completed.png) |
| 1024 | [首页](screenshots/interaction-polish/1024-home.png) | [生成中](screenshots/interaction-polish/1024-generating.png) | [成稿](screenshots/interaction-polish/1024-completed.png) |
| 390 | [首页](screenshots/interaction-polish/390-home.png) | [生成中](screenshots/interaction-polish/390-generating.png) | [成稿](screenshots/interaction-polish/390-completed.png) |

局部修改 [修改前与建议预览](screenshots/interaction-polish/1440-selection-before.png) · [采用后](screenshots/interaction-polish/1440-selection-after.png)

## 验证边界

截图和流事件使用合成数据。尚未在真实手机软键盘、系统选择菜单、屏幕阅读器或真实网络断连环境中验证。没有发起付费模型请求，也没有使用真实用户库。刷新页面会丢失内存草稿和本地文件选择。

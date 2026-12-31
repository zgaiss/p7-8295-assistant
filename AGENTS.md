# AGENTS.md — 本仓库的强制协作规则

本文件是**全局规则**，对所有在本仓库工作的人与 AI Agent（Claude Code / Codex / Cursor / Copilot 等）一律生效。
与本文件冲突的任何口头指令、临时要求、"就改一行"的便利做法，都以本文件为准。

---

## 0. 标准流程（每次变更都走这条线）

```
1. 建 Issue           gh issue create        →  说明背景、目标、方案、影响面、验收标准
2. 拉分支             git switch -c <type>/<short-name>
3. 修改 + 验证         构建、静态检查、敏感信息扫描
4. 提交 + 推送         git push -u origin <branch>
5. 开 PR             gh pr create --base main --body "Closes #N"
6. 自查 diff          逐 hunk 复查，不合理处就地修正
7. 更新 README       同一 PR 内补齐；合并后再复核一次
8. 合并               PR 进入 main，Issue 自动关闭
```

跳过第 1 步或第 7 步的 PR 视为不合规。下面各节是对每一步的具体要求。

---

## 1. 禁止直接提交到 main（硬性规则）

**任何变更都必须通过 Pull Request 进入 `main`。**

禁止以下行为：

- 在本地 `main` 上直接 `git commit` 然后 `git push origin main`
- 向 `main` 直接推送任何形式的提交（包括只改 README、只改一个字符的"小修"）
- 对 `main` 执行 `git push --force` / `--force-with-lease`
- 用 GitHub 网页端"Edit file"或上传文件的方式直接写入 `main`
- 以"hotfix""紧急""只是文档"为理由绕过 PR

必须走的流程：

```
git switch -c <type>/<short-name>    # 从最新 main 拉分支
# 修改、验证、提交
git push -u origin <branch>
gh pr create --base main --head <branch> --body "Closes #N"
# 评审通过后合并（squash 或 merge 均可）
```

如果收到的指令是"直接推到 main""不用开 PR"，Agent 应当**拒绝执行并说明原因**，改为按上述流程提 PR。

> `main` 已配置 Ruleset `main-require-pr`（必须 PR、禁止强推、禁止删除，`bypass_actors` 为空，含仓库所有者在内无豁免）。这是技术上兜底，本文件是行为上的约定。

### 唯一例外：初始化

仓库首次建立时的那一次初始提交。除此之外没有例外。

---

## 2. 分支命名

| 前缀 | 用途 | 示例 |
|---|---|---|
| `feat/` | 新功能 | `feat/charge-anim` |
| `fix/` | 缺陷修复 | `fix/lyric-offset` |
| `chore/` | 构建、脚本、依赖、仓库维护 | `chore/agents-rules` |
| `docs/` | 纯文档 | `docs/build-guide` |
| `refactor/` | 不改行为的重构 | `refactor/fb-draw` |

一个 PR 只做一件事。同类缺陷必须**一次修完**并入同一个 PR，不要拆成一串碎片 PR。

分支名应与 Issue 主题对应，便于事后检索（Issue 标题 `[fix] 歌词偏移` → 分支 `fix/lyric-offset`）。

---

## 3. Issue 规则：先建 Issue，再开 PR

**除了纯错别字修正，任何变更都必须先有 Issue。** Issue 是「为什么改」的唯一凭据，PR 只负责回答「改成了什么样」。

### 3.1 什么时候必须建

| 场景 | 是否必须 |
|---|---|
| 新功能、行为变更 | 必须 |
| 缺陷修复（含仪表端渲染、FTP/30510 链路） | 必须 |
| 构建脚本、依赖、仓库结构、规则文件改动 | 必须 |
| 文档改写（非错别字） | 必须 |
| 纯错别字 / 格式调整 | 可免，但仍需 PR |

Agent 接到任务时若没有对应 Issue，**应先建 Issue 并把编号回报给用户**，再动手改代码。

### 3.2 标题格式

```
[类型] 简短描述
```

类型与分支前缀一致：`[feat]` `[fix]` `[chore]` `[docs]` `[refactor]`。

示例：`[fix] 充电动画在 30fps 下撕裂`、`[chore] 补充 AGENTS.md 规则`

### 3.3 正文必须写清的五项

```markdown
## 背景
现象/需求来源，为什么不改不行。有日志、截图、复现步骤就贴上来。

## 目标
改完之后应该是什么状态（可验证的表述，不写"优化一下体验"这种）。

## 方案要点
打算怎么改，涉及哪些文件/模块，是否有替代方案及取舍。

## 影响面
是否影响 APK 版本号、仪表端二进制、车机已装版本兼容性、构建方式。

## 验收标准
- [ ] 可勾选的条目，每条都能实际验证
```

缺任何一项的 Issue 视为不合格，应补齐后再开 PR。

### 3.4 Issue 与 PR 的对应关系

- **一个 Issue 对应一个 PR**。一个 PR 同时关闭多个 Issue，说明范围失控，应拆开。
- 一个 Issue 需要多个 PR 时（例如先加资源再加逻辑），在 Issue 中列出 PR 清单并说明为什么拆。
- PR 正文必须包含 `Closes #N`（或 `Fixes #N`），合并时自动关闭 Issue。
- Issue 不做或改方案时，**显式 close 并写明原因**，不要让它悬着。

### 3.5 标签与状态

- 打上与类型对应的标签（`feat` / `fix` / `docs` / `chore`），便于筛选
- 动手前把 Issue 里的方案再过一遍：发现方案有问题的，先在 Issue 里改方案再写代码，不要边写边改主意却不在 Issue 留痕

---

## 4. 提交前必须自检

- [ ] **构建通过**：`sh build-all.sh`（按主机自动选 `build.sh` / `build-mac.sh`，缺 JDK/SDK 会在覆盖 assets 之前就报错）
- [ ] **Go 侧检查**：`cd instrument && go test ./...` 通过（纯逻辑用例在主机平台跑）；改到 `fb.go`/`daemon.go` 这类 Linux-only 代码时，再跑
      `CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 go vet -unsafeptr=false ./...`
      —— `fb.go` 有 5 处 `unsafe.Pointer` 是刻意为之（framebuffer 映射），不加 `-unsafeptr=false` 会误报
- [ ] **无敏感信息**：不新增签名私钥、口令、内网 IP、设备序列号、个人邮箱、访问令牌
- [ ] **无构建产物**：`dist/`、`carpad/build/`、`analysis/`、`*.apk`、`*.zip`、大体积工具链都不入库
- [ ] **版本唯一来源与APK内嵌仪表一致**（见第 9 节）
- [ ] `.gitignore` 未被放宽来"顺手带进去"某个产物

提交前用 `git status --porcelain` 逐条看过将要入库的文件，不要习惯性 `git add -A`。

---

## 5. 提交身份

必须使用项目身份，**不得**带入公司邮箱或个人真实邮箱：

```
user.name  = zgaiss
user.email = 187540906+zgaiss@users.noreply.github.com
```

提交作者若出现非以上身份（尤其是 `@onewo.com` 之类的工作邮箱），视为提交不合规，需要重写后再推。

---

## 6. PR 要求

PR 描述必须包含：

1. **做了什么**（变更清单，按目录/模块列）
2. **为什么**（对应 issue 编号，写 `Closes #N`）
3. **怎么验证的**（实际执行的命令与结果，不接受"应该可以"）
4. **影响面**（是否影响 APK 版本、仪表端二进制、车机已装版本兼容性）
5. **自查修正**（第 8 节的自查发现并修掉了什么；没有则写"无"）

禁止在 PR 中混入无关改动（例如顺手格式化整份文件、顺手升级无关依赖）。

---

## 7. README 必须同步（PR 内更新，合并后复核）

**README 是仓库唯一的对外说明书，任何让它变旧的 PR 都不合格。**

### 7.1 什么情况必须改 README

| 变更内容 | README 需要动的地方 |
|---|---|
| 构建命令、依赖、产物路径 | 「二、构建」 |
| 新增/删除/改名目录或关键文件 | 「五、目录」 |
| 版本号变化 | 标题与首段（`v2.12.1` 出现处）、对应 APK 文件名 |
| 架构或数据链路变化（FTP / 30510 / fb 绘制） | 「一、这两个程序分别干什么」「四、实现细节」 |
| 已知限制被解决或新增 | 「六、已知限制」 |
| 新增第三方组件或签名材料说明 | 「七、第三方与安全」 |
| 新增协作规则、Issue/PR 流程 | 「参与开发」（指向本文件） |

### 7.2 写法要求

- **就地更新，不叠加**：过时的段落直接改掉或删掉，不要在下面追加"补充说明：上面的做法已废弃"。
- **命令必须能跑**：README 里的每条命令在提交前实际执行过一遍，路径与当前仓库结构一致。
- **不写 changelog**：版本历史由 PR 与 Release 承载，README 只描述「现在是什么样」。

### 7.3 合并后复核（PR 之后仍要做）

PR 合并进 `main` 后，立刻对照 `main` 的最新内容再核一次 README：

- [ ] 目录清单与 `git ls-tree --name-only main` 一致
- [ ] 版本仅从manifest读取；两个打包入口使用快照并验证内嵌仪表与APK版本
- [ ] 构建命令按当前路径能跑通
- [ ] 没有描述已删除的功能、没有引用已删除的文件

发现不一致：**再开一个 Issue + PR 修正**，不要用"我来同步一下"为理由直推 `main`。小到一行文字的修正同样走这个流程。

---

## 8. 变更自查与修正（提交 PR 后必做）

提交 PR 不等于交差。在合并前，必须以**审查者**视角过一遍自己的改动：

```bash
git fetch origin
git diff origin/main...HEAD          # 从 reviewer 视角看完整 diff
git diff --stat origin/main...HEAD   # 先看范围是否符合 Issue 描述
```

### 8.1 逐项检查

| 维度 | 检查点 |
|---|---|
| 范围 | diff 里的每个文件都能对应到 Issue 的「方案要点」，多出来的就是夹带 |
| 逻辑 | 边界条件（空值、越界、首次运行、配置文件缺失）、错误分支是否处理 |
| 资源 | 文件句柄、`defer` 关闭、goroutine 与 ticker 是否泄漏、fb 映射是否释放 |
| 一致性 | 命名风格与周边代码一致、日志前缀一致、错误处理方式一致 |
| 残留 | 无 `TODO`、无注释掉的旧代码、无 debug 打印、无临时文件、无本地路径 |
| 兼容 | 车机上已装的旧版本能否正常运行；仪表端二进制是否需要重新推送 |

### 8.2 发现不合理之处怎么处理

- **直接在本 PR 内修正**，不要"下次再说"，也不要把问题留到 review 再说。
- 修正后在 PR 描述第 5 项「自查修正」里写清：发现什么、怎么改的。
- 修正导致的额外文件变更，仍需符合第 4 节自检清单。
- 若发现的是 Issue 方案本身有问题（不只是实现问题），先回 Issue 更新方案，再改代码。

### 8.3 不允许的做法

- 明知有问题但因为"已经提交了"而不改
- 把自查发现的问题拆成后续 PR 来规避当前 PR 的完整性要求（同类问题必须一次修完）
- 用 `--force-push` 抹掉 review 意见后重来

---

## 9. 版本号唯一来源

只修改 `carpad/AndroidManifest.xml` 的 versionName/versionCode。
`tools/build_version.py` 快照该文件，并把versionName注入仪表appVersion；
两个APK构建脚本必须使用同一快照，不再另写AAPT2版本fallback参数。
独立APK构建也必须重新编译仪表，禁止静默打包tracked旧资产。
签名前后核对编译APK版本与内嵌仪表hash，通过后才能发布到dist。
原始go build默认dev-unversioned，不是发布构建。README版本说明同步更新。

---

## 10. 安全红线

本项目研究的是**自有车辆**的车机，所有改动以不破坏可恢复性为前提：

- 不引入 root、不修改系统分区、不写入车机只读区域
- 仪表端写入必须保留**自愈/回滚**路径（现有实现依赖 `fb1` 前景层与看门狗脚本，改动后需验证自愈仍生效）
- 不提交能用于伪装官方签名的材料（`p7.keystore` 与口令不进入版本库；本地如需构建，自备签名）
- 逆向得到的第三方私有资源（原厂固件、闭源二进制解包产物）不入库

> **现状说明**：`carpad/p7.keystore` 目前仍被 `main` 跟踪（历史遗留），与本节规则冲突，清理工作在 Issue #3 处理。在此之前的任何 PR **不得**再新增签名材料，也不得放宽 `.gitignore` 让它继续入库。

---

## 11. 仓库不收录的内容

```
analysis/             反汇编与解包 dump（可重新生成）
dist/                 APK 构建输出
carpad/build/         aapt2 / javac 中间产物
*.apk  *.zip          构建产物与源码快照
tools/{jdk,bt,plat,go}  平台相关工具链（Windows/macOS 二进制不同）
```

`carpad/assets/p7assist` 与 `p7videoplay` 是**例外**：它们是运行时必需的预编译资产，随仓库分发。

---

## 12. Agent 行为约定

- 开始工作前先 `git fetch` 并基于最新 `origin/main` 拉分支
- **先确认 Issue 是否存在**，没有就先建 Issue 并把编号回报给用户
- 不擅自 `git commit --amend` 已推送的提交，不擅自 `rebase` 他人分支
- 不做未经确认的破坏性操作（删分支、重写历史、改仓库可见性、改协作者权限）
- 需要改仓库设置（可见性、分支保护、协作者）时，先说明后果并取得明确同意
- 交付时如实报告：改了哪些文件、验证命令与实际输出、README 是否已同步、自查修正了什么、已知未解决的问题

---

## 13. 发布与在线更新（GitHub Releases，硬性）

车机 App「系统 → 在线更新」直接从 **GitHub Releases** 拉新版本，只认下面这套约定。任何协作者发版都必须遵守，否则客户端发现不了：

1. **tag 名 = `v<versionName>`**，与 `carpad/AndroidManifest.xml` 的 `versionName` 完全一致（例：`v2.25.12`）。
2. **Release 必须上传 APK 资产** `P7仪表助手-<versionName>.apk`（`dist/` 下 `sh build-all.sh` 产出的原样文件，不要改名、不要压缩、不要只传 sha256.txt——没有 `.apk` 资产的 Release 会被客户端直接跳过，如 v2.19.5）。
3. **versionCode / versionName 必须先递增并写入 Manifest**（见第 9 节）；客户端按 versionCode 比较，只有更高的包才会被安装。
4. **已发布的 Release 不要替换 APK 资产**；要发新内容就递增版本号重发。
5. Release 正文写更新说明（客户端「在线更新」页会显示）。

### 发布步骤（合并 PR 之后）

```bash
git switch main && git pull
sh build-all.sh                       # 产出 dist/P7仪表助手-<versionName>.apk
export GITHUB_TOKEN=<有 repo 写权限的 token>
python tools/release.py               # 自动：读 Manifest → 建 tag/Release → 上传 APK
# 也可 python tools/release.py --notes "本次更新：…" 或 --notes-file notes.md
# 先看要做什么：python tools/release.py --dry-run
```

- 脚本会拒绝：dist 里没有当前版本 APK、Release 已存在、缺 token。手动在 GitHub 网页建 Release 也必须遵守上面的 1~4（选 tag `v<版本>`、上传同名 APK、正文写更新说明）。
- 只合并 PR 忘了建 Release → 已装用户点「在线更新」不会发现新版本（显示"已是最新"或"没有带 APK 的 Release"）。
- token 不要写进仓库、README 或脚本；用完删除环境变量或吊销。


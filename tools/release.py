#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""发布新版：按仓库的在线更新约定，建 tag v<versionName> 的 GitHub Release 并上传 APK。

在线更新客户端（App「系统 → 在线更新」）只认 GitHub Releases，约定（硬性）：
  - tag 必须是 v<versionName>，与 carpad/AndroidManifest.xml 的 versionName 完全一致
  - 必须上传资产 P7仪表助手-<versionName>.apk（dist 下构建出来的原样包，不要改名压缩）
  - 没有 APK 资产的 Release 会被客户端跳过（例如 v2.19.5 只有 sha256.txt 就等于无效）
  - 已发布的 Release 不要替换 APK；要发新内容就递增版本号（客户端按 versionCode 判断，更高才会安装）

用法（在仓库根目录）：
  sh build-all.sh                 # 先构建出 dist/P7仪表助手-<ver>.apk
  python tools/release.py         # 建 Release 并上传 APK（更新说明自动取 git log）
  python tools/release.py --notes "本次更新：…"
  python tools/release.py --notes-file notes.md
  python tools/release.py --dry-run

环境变量：GITHUB_TOKEN 或 GH_TOKEN（对该仓库有 repo 写权限的 GitHub token）。
"""
import argparse
import json
import os
import re
import subprocess
import sys
import urllib.error
import urllib.parse
import urllib.request

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
MANIFEST = os.path.join(ROOT, "carpad", "AndroidManifest.xml")
API = "https://api.github.com"
UA = "p7-release-script"


def git(*cmd):
    try:
        return subprocess.run(["git", *cmd], cwd=ROOT, capture_output=True, text=True).stdout.strip()
    except Exception:
        return ""


def manifest_version():
    s = open(MANIFEST, encoding="utf-8").read()
    name = re.search(r'android:versionName="([^"]+)"', s).group(1)
    code = int(re.search(r'android:versionCode="(\d+)"', s).group(1))
    return name, code


def repo_slug():
    url = git("remote", "get-url", "origin")
    m = re.search(r"github\.com[:/]([^/]+)/([^/.]+)", url)
    return f"{m.group(1)}/{m.group(2)}" if m else "zgaiss/p7-8295-assistant"


def git_notes():
    tags = git("tag", "--sort=-creatordate").splitlines()
    rng = f"{tags[0]}..HEAD" if tags and tags[0] else "-20"
    log = git("log", "--pretty=format:- %s", rng)
    if not log:
        log = git("log", "--pretty=format:- %s", "-15")
    return "## 更新内容\n\n" + log


def api(method, url, token, data=None, raw=None, ctype=None):
    headers = {
        "Authorization": f"Bearer {token}",
        "Accept": "application/vnd.github+json",
        "User-Agent": UA,
    }
    body = None
    if raw is not None:
        body = raw
        headers["Content-Type"] = ctype or "application/octet-stream"
    elif data is not None:
        body = json.dumps(data).encode("utf-8")
        headers["Content-Type"] = "application/json"
    req = urllib.request.Request(url, data=body, headers=headers, method=method)
    try:
        with urllib.request.urlopen(req, timeout=180) as r:
            return json.loads(r.read().decode("utf-8") or "{}")
    except urllib.error.HTTPError as e:
        detail = e.read().decode("utf-8", "replace")[:300]
        raise SystemExit(f"GitHub API {e.code} ({method} {url}): {detail}")


def release_exists(repo, tag, token):
    req = urllib.request.Request(
        f"{API}/repos/{repo}/releases/tags/{tag}",
        headers={"Authorization": f"Bearer {token}", "Accept": "application/vnd.github+json", "User-Agent": UA},
    )
    try:
        urllib.request.urlopen(req, timeout=30)
        return True
    except urllib.error.HTTPError as e:
        if e.code == 404:
            return False
        raise SystemExit(f"GitHub API {e.code}: {e.read().decode('utf-8', 'replace')[:200]}")


def main():
    try:
        sys.stdout.reconfigure(encoding="utf-8", errors="replace")
    except Exception:
        pass
    ap = argparse.ArgumentParser(description="发布 GitHub Release 并上传在线更新用的 APK")
    ap.add_argument("--repo", default=None, help="owner/name，默认从 git remote 解析")
    ap.add_argument("--notes", default=None, help="Release 正文（更新说明）")
    ap.add_argument("--notes-file", default=None, help="从文件读取 Release 正文")
    ap.add_argument("--dry-run", action="store_true", help="只检查不调用 GitHub API")
    args = ap.parse_args()

    name, code = manifest_version()
    tag = f"v{name}"
    apk = os.path.join(ROOT, "dist", f"P7仪表助手-{name}.apk")
    if not os.path.exists(apk):
        raise SystemExit(f"找不到 {apk}\n先执行 sh build-all.sh 构建当前 Manifest 版本（{name} / {code}）")
    body = args.notes
    if body is None and args.notes_file:
        body = open(args.notes_file, encoding="utf-8").read()
    if body is None:
        body = git_notes()
    repo = args.repo or repo_slug()
    asset = f"P7仪表助手-{name}.apk"
    branch = git("rev-parse", "--abbrev-ref", "HEAD") or "?"
    print(f"仓库      {repo}\n分支      {branch}\n版本      {tag} (versionCode {code})\nAPK       {apk} ({os.path.getsize(apk)} 字节)")
    print(f"资产名    {asset}\n标题      P7 仪表助手 {tag}\n")
    if branch != "main":
        print("⚠ 当前不在 main 分支：建议先合并到 main 再发布（Release 的 target_commitish 固定用 main）")
    if args.dry_run:
        print("--dry-run：不调用 GitHub API。Release 正文预览：\n" + body)
        return
    token = os.environ.get("GITHUB_TOKEN") or os.environ.get("GH_TOKEN")
    if not token:
        raise SystemExit("缺少 GITHUB_TOKEN / GH_TOKEN 环境变量（需要 repo 写权限）")
    if release_exists(repo, tag, token):
        raise SystemExit(f"{tag} 的 Release 已经存在，不覆盖。要重发请先删除旧 Release，或递增版本号后再发。")
    rel = api("POST", f"{API}/repos/{repo}/releases", token, data={
        "tag_name": tag,
        "name": f"P7 仪表助手 {tag}",
        "body": body,
        "target_commitish": "main",
    })
    upload = rel["upload_url"].split("{")[0]
    with open(apk, "rb") as f:
        raw = f.read()
    res = api("POST", upload + "?name=" + urllib.parse.quote(asset), token, raw=raw)
    print(f"已发布：{rel.get('html_url')}\n资产：{res.get('name')} ({res.get('size')} 字节)\n"
          f"客户端「系统 → 在线更新」现在可以发现并下载 {tag}")


if __name__ == "__main__":
    main()

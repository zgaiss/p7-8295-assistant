#!/bin/sh
# 长连接客户端主机回归：IcLink 的收发/断流重连/停止后不复用旧状态。
# 只跑纯 Java（java.net），不含 Android 或仪表链路。
set -eu
ROOT=$(CDPATH= cd -- "$(dirname "$0")/.." && pwd)
cd "$ROOT"
python3 tests/link_run_host_tests.py

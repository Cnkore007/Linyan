#!/bin/zsh
set -eu
umask 077
cd "${0:A:h}"
export PATH="/opt/homebrew/bin:/usr/bin:/bin:/usr/sbin:/sbin"
echo '正在检查本机语音服务，首次启动需要加载中英文模型。'
.venv/bin/python support.py
echo '灵衍已在浏览器中打开。可以关闭此终端窗口。'

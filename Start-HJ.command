#!/bin/bash
set -euo pipefail
umask 077
cd "$(dirname "$0")"
export PATH="/usr/local/bin:/opt/homebrew/bin:/Applications/Docker.app/Contents/Resources/bin:$PATH"
state="$HOME/Library/Application Support/Sub2api-HJ-V1"
mkdir -p "$state"
chmod 700 "$state"
envfile="$state/local.env"
stage='检查源代码'
trap 'echo "启动中断，当前步骤为 $stage。上方有具体错误。请勿分享密码或 local.env。"' ERR
echo "1/4  检查托管版源代码和 Docker Desktop"
[[ "$(uname -s)" == Darwin ]] || { echo '请在 Mac 上使用此脚本。'; exit 1; }
for file in Dockerfile deploy/compose-hj.yaml frontend/src/views/supplier/SupplierView.vue backend/internal/server/routes/supplier.go; do
  [[ -f "$file" ]] || { echo "目录不完整，缺少 $file。请解压整个托管分支。"; exit 1; }
done
stage='连接本机 Docker Desktop'
command -v docker >/dev/null || { echo '未找到 Docker Desktop，请先安装并打开。'; exit 1; }
unset DOCKER_HOST DOCKER_CONTEXT COMPOSE_FILE COMPOSE_PROJECT_NAME COMPOSE_PROFILES COMPOSE_ENV_FILES DOCKER_DEFAULT_PLATFORM
open -a Docker || { echo '无法打开 Docker Desktop。'; exit 1; }
context=desktop-linux
localdocker(){ docker --context "$context" "$@"; }
for ((i=0;i<90;i++)); do
  for context in desktop-linux default; do
    if [[ "$(docker context inspect "$context" --format '{{.Endpoints.docker.Host}}' 2>/dev/null || true)" == unix://* ]] && localdocker info >/dev/null 2>&1; then break 2; fi
  done
  sleep 2
done
if [[ "$i" -ge 90 ]]; then echo '未连接到本机 Docker Desktop，请检查其启动状态。'; exit 1; fi
localdocker compose version
stage='准备本地数据卷和初始密码'
if [[ ! -f "$envfile" ]]; then
  if localdocker volume inspect hjlocalv1_db >/dev/null 2>&1; then
    echo "发现已有数据库，缺少 $envfile 。请从备份恢复此文件，现有数据未删除。"; exit 1
  fi
  tmp=$(mktemp "$state/config.XXXXXX")
  for key in POSTGRES_PASSWORD REDIS_PASSWORD JWT_SECRET TOTP_ENCRYPTION_KEY ADMIN_PASSWORD CLIENT_PASSWORD; do
    value=$(openssl rand -hex 32)
    printf '%s=%s\n' "$key" "$value" >> "$tmp"
  done
  echo 'ADMIN_EMAIL=admin@hj.example' >> "$tmp"
  ln "$tmp" "$envfile"
  rm "$tmp"
fi
chmod 600 "$envfile"
unset ADMIN_EMAIL ADMIN_PASSWORD POSTGRES_PASSWORD POSTGRES_DB POSTGRES_USER REDIS_PASSWORD JWT_SECRET TOTP_ENCRYPTION_KEY
compose(){ localdocker compose --env-file "$envfile" -p hjlocalv1 -f deploy/compose-hj.yaml "$@"; }
compose config -q
echo '2/4  从本地源代码构建托管版，首次需要下载依赖，可能需要几分钟。'
stage='启动容器'
if ! compose up -d --build --wait --wait-timeout 300; then
  compose ps -a || true
  echo '服务未就绪。可在 Docker Desktop 的 hjlocalv1 项目内查看具体容器日志。'
  exit 1
fi
base=http://127.0.0.1:18081
clientbase=http://localhost:18081
request(){ /usr/bin/curl -q --noproxy '*' --connect-timeout 5 --max-time 30 -fsS "$@"; }
echo '3/4  检查管理员端和客户端'
stage='本地页面检查'
request "$base/health" >/dev/null
request "$base/admin/suppliers" >/dev/null
request "$clientbase/supplier" >/dev/null
stage='打开管理员端和客户端'
echo '4/4  正在打开两个独立的登录页面。'
echo "初始密码位于 $envfile 中的 ADMIN_PASSWORD 和 CLIENT_PASSWORD，勿外发此文件。"
open "$clientbase/supplier" "$base/admin/suppliers"
if [[ -f "$state/initialized" ]]; then exit 0; fi
password=$(sed -n 's/^ADMIN_PASSWORD=//p' "$envfile")
client=$(sed -n 's/^CLIENT_PASSWORD=//p' "$envfile")
login(){
  printf '{"email":"%s@hj.example","password":"%s"}' "$1" "$2" |
    request -H 'Content-Type: application/json' --data-binary @- "$base/api/v1/auth/login" |
    sed -nE 's/.*"access_token"[[:space:]]*:[[:space:]]*"([A-Za-z0-9._-]+)".*/\1/p'
}
admin_request(){
  request -H @<(printf 'Authorization: Bearer %s\n' "$token") "$@"
}
ready(){
  printf '客户端  client@hj.example  初始密码 %s\n' "$client"
  touch "$state/initialized"
  exit 0
}
stage='首次登录检查'
if ! token=$(login admin "$password") || [[ -z "$token" ]]; then
  echo '管理员初始密码未通过验证。如已修改，请使用当前账号登录并在用户管理中添加普通用户。'
  exit 0
fi
printf '管理员  admin@hj.example  初始密码 %s\n' "$password"
if [[ -n "$(login client "$client" 2>/dev/null)" ]]; then ready; fi
echo '请先在 127.0.0.1 页面登录管理员，阅读原生合规声明并自行决定是否确认。'
echo '启动器最多等待 15 分钟。确认后将创建普通账号并在这里显示密码。关闭终端不会停止服务。'
for ((i=0;i<90;i++)); do
  if ! status=$(admin_request "$base/api/v1/admin/compliance"); then break; fi
  if printf '%s' "$status" | grep -Eq '"required"[[:space:]]*:[[:space:]]*false'; then
    if printf '{"email":"client@hj.example","role":"user","password":"%s","concurrency":2}' "$client" |
      admin_request -H 'Content-Type: application/json' --data-binary @- "$base/api/v1/admin/users" >/dev/null &&
      [[ -n "$(login client "$client")" ]]; then ready; fi
    break
  fi
  sleep 10
done
echo '普通账号尚未验证。完成管理员确认后可重新运行启动器，或直接使用已有普通账号。'

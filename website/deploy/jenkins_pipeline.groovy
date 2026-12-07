// Jenkins Declarative Pipeline Template — AgentDeck 3D Website
// 正式任务推荐直接指向 website/Jenkinsfile；本文件保留为完全等价的同源部署模板（零硬编码服务器与路径信息）。
//
// 触发策略：
//   - 手动点击「立即构建」(UserIdCause) : 验证、构建并同步静态站点
//   - 自动推送 / Webhook 触发           : 仅验证、构建并归档 build-info.txt，不触碰生产目录
//   - 若需自动触发也部署                : 在 Jenkins 全局环境变量中显式设置 AGENTDECK_AUTO_DEPLOY=true
//
// 目标配置（推荐通过 Jenkins「系统管理 -> Managed files」维护唯一一份 deploy_targets_json）：
//   - Managed File ID: deploy_targets_json（projects.agent_deck -> servers.us_5）
//   - 亦支持环境变量覆盖或兜底：AGENTDECK_DEPLOY_HOST / PORT / DIR / CRED_ID / KNOWN_HOSTS_CRED_ID / SITE_URL
//   - AGENTDECK_RELEASE_BASE_URL    : 可选，覆盖默认版本清单基址（默认 https://ossacc.itssx.com/releases/agent_deck）
//   - AGENTDECK_AUTO_DEPLOY         : 可选，设为 true 允许 Webhook 自动部署（默认 false，仅手动触发发布）
pipeline {
    agent any

    tools {
        nodejs 'v26'
    }

    options {
        disableConcurrentBuilds()
        timestamps()
        buildDiscarder(logRotator(numToKeepStr: '10', artifactNumToKeepStr: '10'))
        timeout(time: 15, unit: 'MINUTES')
    }

    environment {
        TZ = 'Asia/Shanghai'
        VITE_RELEASE_BASE_URL = 'https://ossacc.itssx.com/releases/agent_deck'
    }

    stages {
        stage('Prepare Build Metadata') {
            steps {
                script {
                    env.RELEASE_COMMIT = sh(returnStdout: true, script: 'git rev-parse HEAD').trim()
                    env.APP_VERSION = sh(
                        returnStdout: true,
                        script: 'node -e "const p=require(\'./package.json\'); process.stdout.write(String(p.version || \'\'));"'
                    ).trim()
                    def userCauses = currentBuild.getBuildCauses('hudson.model.Cause$UserIdCause')
                    def isManual = userCauses != null && !userCauses.isEmpty()
                    def allowAuto = (env.AGENTDECK_AUTO_DEPLOY ?: '').trim().equalsIgnoreCase('true')
                    env.DEPLOY_REQUESTED = (isManual || allowAuto) ? 'true' : 'false'

                    currentBuild.displayName = "#${env.BUILD_NUMBER} website ${env.RELEASE_COMMIT.take(8)}"
                    currentBuild.description = "${env.DEPLOY_REQUESTED == 'true' ? 'Deploy' : 'CI Verify'} | app v${env.APP_VERSION ?: '?'} | ${env.RELEASE_COMMIT.take(12)}"
                }
            }
        }

        stage('Install Dependencies') {
            steps {
                dir('website') {
                    sh '''#!/usr/bin/env bash
set -euo pipefail
node -v
pnpm -v
pnpm install --frozen-lockfile
'''
                }
            }
        }

        stage('Typecheck & Production Build') {
            steps {
                script {
                    def customFeed = (env.AGENTDECK_RELEASE_BASE_URL ?: '').trim()
                    def buildEnv = customFeed ? ["VITE_RELEASE_BASE_URL=${customFeed}"] : []
                    withEnv(buildEnv) {
                        dir('website') {
                            sh '''#!/usr/bin/env bash
set -euo pipefail
pnpm run check:locales
pnpm run build
test -s dist/index.html
test -d dist/assets

BUILD_TIME_CN="$(TZ=Asia/Shanghai date '+%Y-%m-%d %H:%M:%S +0800')"
cat > dist/build-info.txt <<EOF
project=agent_deck_website
app_version=v${APP_VERSION:-unknown}
build_number=${BUILD_NUMBER:-local}
commit=${RELEASE_COMMIT:-unknown}
release_feed=${VITE_RELEASE_BASE_URL}
built_at=${BUILD_TIME_CN}
EOF
test -s dist/build-info.txt
'''
                        }
                    }
                }
            }
        }

        stage('Deploy Static Site') {
            when {
                expression { env.DEPLOY_REQUESTED == 'true' }
            }
            steps {
                script {
                    def target = [:]
                    try {
                        configFileProvider([configFile(fileId: 'deploy_targets_json', variable: 'DEPLOY_TARGETS_FILE')]) {
                            withEnv(['TARGET_PROJECT=agent_deck']) {
                                def lines = sh(returnStdout: true, script: '''node -e '
                                    const fs = require("fs");
                                    const cfg = JSON.parse(fs.readFileSync(process.env.DEPLOY_TARGETS_FILE, "utf8"));
                                    const proj = (cfg.projects || {})[process.env.TARGET_PROJECT] || {};
                                    const srv = (cfg.servers || {})[proj.server] || {};
                                    process.stdout.write([srv.host || "", srv.port ?? "", proj.deploy_dir || "", srv.cred_id || "", srv.known_hosts_cred_id || "", proj.site_url || ""].join(String.fromCharCode(10)));
                                ' ''').split(/\r?\n/, -1)
                                if (lines.length >= 6) {
                                    target = [host: lines[0].trim(), port: lines[1].trim(), dir: lines[2].trim(), credId: lines[3].trim(), knownHostsCredId: lines[4].trim(), siteUrl: lines[5].trim()]
                                }
                            }
                        }
                    } catch (ignored) {
                        echo 'Managed File deploy_targets_json not found; falling back to environment variables.'
                    }

                    def deployHost = (env.AGENTDECK_DEPLOY_HOST ?: target.host ?: '').trim()
                    def deployPort = (env.AGENTDECK_DEPLOY_PORT ?: target.port ?: '').trim()
                    def deployDir = (env.AGENTDECK_DEPLOY_DIR ?: target.dir ?: '').trim()
                    def deployCredId = (env.AGENTDECK_DEPLOY_CRED_ID ?: target.credId ?: '').trim()
                    def knownHostsCredId = (env.AGENTDECK_KNOWN_HOSTS_CRED_ID ?: target.knownHostsCredId ?: '').trim()
                    def siteUrl = (env.AGENTDECK_SITE_URL ?: target.siteUrl ?: '').trim()

                    def missing = []
                    if (!deployHost) missing << 'host (deploy_targets_json / AGENTDECK_DEPLOY_HOST)'
                    if (!deployPort) missing << 'port (deploy_targets_json / AGENTDECK_DEPLOY_PORT)'
                    if (!deployDir) missing << 'deploy_dir (deploy_targets_json / AGENTDECK_DEPLOY_DIR)'
                    if (!deployCredId) missing << 'cred_id (deploy_targets_json / AGENTDECK_DEPLOY_CRED_ID)'
                    if (!missing.isEmpty()) {
                        error("Missing deploy target configuration: ${missing.join(', ')}")
                    }
                    if (deployDir == '/') {
                        error('AGENTDECK_DEPLOY_DIR cannot be /')
                    }

                    def creds = [
                        usernamePassword(
                            credentialsId: deployCredId,
                            usernameVariable: 'SSH_USER',
                            passwordVariable: 'SSHPASS'
                        )
                    ]
                    if (knownHostsCredId) {
                        creds << file(credentialsId: knownHostsCredId, variable: 'KNOWN_HOSTS_FILE')
                    }

                    withEnv([
                        "DEPLOY_HOST=${deployHost}",
                        "DEPLOY_PORT=${deployPort}",
                        "DEPLOY_DIR=${deployDir}",
                        "SITE_URL=${siteUrl}",
                    ]) {
                        withCredentials(creds) {
                            sh '''#!/usr/bin/env bash
set +x
set -euo pipefail
export SSHPASS
for tool in sshpass rsync ssh; do
    if ! command -v "${tool}" >/dev/null 2>&1; then
        echo "Missing ${tool} on Jenkins agent." >&2
        exit 1
    fi
done

CTRL_SOCK="/tmp/agentdeck_ssh_${DEPLOY_HOST//[^A-Za-z0-9]/_}_${DEPLOY_PORT}_$$"
cleanup() {
    ssh -S "${CTRL_SOCK}" -O exit "${SSH_USER}@${DEPLOY_HOST}" >/dev/null 2>&1 || true
    rm -f -- "${CTRL_SOCK}" "/tmp/agentdeck_online_build_info_$$.txt"
}
trap cleanup EXIT

SSH_ARGS=(
    -p "${DEPLOY_PORT}"
    -o ConnectTimeout=15
    -o ServerAliveInterval=15
    -o ServerAliveCountMax=3
    -o ControlMaster=auto
    -o "ControlPath=${CTRL_SOCK}"
    -o ControlPersist=60
)
if [[ -n "${KNOWN_HOSTS_FILE:-}" && -s "${KNOWN_HOSTS_FILE}" ]]; then
    SSH_ARGS+=(-o StrictHostKeyChecking=yes -o "UserKnownHostsFile=${KNOWN_HOSTS_FILE}" -o GlobalKnownHostsFile=/dev/null)
else
    mkdir -p -m 700 "${HOME}/.ssh"
    SSH_ARGS+=(-o StrictHostKeyChecking=accept-new)
fi

printf -v RSYNC_SSH '%q ' ssh "${SSH_ARGS[@]}"
sshpass -e ssh "${SSH_ARGS[@]}" "${SSH_USER}@${DEPLOY_HOST}" "mkdir -p '${DEPLOY_DIR}'" </dev/null

sshpass -e rsync -avz --delete --partial \
    --exclude '.user.ini' \
    --exclude '.htaccess' \
    --exclude '.well-known/' \
    --exclude 'releases/' \
    -e "${RSYNC_SSH}" \
    website/dist/ "${SSH_USER}@${DEPLOY_HOST}:${DEPLOY_DIR}/"

if [[ -n "${SITE_URL}" ]] && command -v curl >/dev/null 2>&1; then
    ok=0
    for attempt in 1 2 3; do
        if curl -fsS --connect-timeout 10 --max-time 15 "${SITE_URL%/}/build-info.txt" -o "/tmp/agentdeck_online_build_info_$$.txt" && cmp -s "/tmp/agentdeck_online_build_info_$$.txt" website/dist/build-info.txt; then
            ok=1
            break
        fi
        sleep 2
    done
    if [[ "${ok}" != "1" ]]; then
        echo "Online build-info.txt verification failed: ${SITE_URL%/}/build-info.txt" >&2
        exit 1
    fi
fi
'''
                        }
                    }
                }
            }
        }
    }

    post {
        always {
            archiveArtifacts artifacts: 'website/dist/build-info.txt', allowEmptyArchive: true
        }
    }
}

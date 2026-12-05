// Jenkins Declarative Pipeline Template — AgentDeck 3D Website
// 正式任务推荐直接指向 website/Jenkinsfile；本文件保留为同源部署模板（零硬编码服务器与路径信息）。
//
// Jenkins 全局环境变量（系统管理 -> 系统配置 -> 全局属性 -> 环境变量）：
//   - AGENTDECK_DEPLOY_HOST        : 目标服务器 IP 或域名（必填）
//   - AGENTDECK_DEPLOY_PORT        : SSH 端口（必填）
//   - AGENTDECK_DEPLOY_DIR         : 远端站点根目录（必填）
//   - AGENTDECK_DEPLOY_CRED_ID     : Jenkins Username with password 凭据 ID（必填）
//   - AGENTDECK_DEPLOY_KNOWN_HOSTS : 目标服务器固定 SSH 主机公钥（必填，由 ssh-keyscan -p <port> <host> 获取）
pipeline {
    agent any

    tools {
        nodejs 'v26'
    }

    options {
        disableConcurrentBuilds()
        timestamps()
        buildDiscarder(logRotator(numToKeepStr: '10'))
        timeout(time: 15, unit: 'MINUTES')
    }

    environment {
        VITE_RELEASE_BASE_URL = 'https://ossacc.itssx.com/releases/agent_deck'
    }

    stages {
        stage('Install Dependencies') {
            steps {
                dir('website') {
                    sh '''#!/usr/bin/env bash
                        set -euo pipefail
                        npm ci --no-audit --no-fund
                    '''
                }
            }
        }

        stage('Typecheck & Production Build') {
            steps {
                dir('website') {
                    sh '''#!/usr/bin/env bash
                        set -euo pipefail
                        npm run build
                        test -s dist/index.html
                    '''
                }
            }
        }

        stage('Deploy Static Site') {
            steps {
                script {
                    def deployHost = (env.AGENTDECK_DEPLOY_HOST ?: '').trim()
                    def deployPort = (env.AGENTDECK_DEPLOY_PORT ?: '').trim()
                    def deployDir = (env.AGENTDECK_DEPLOY_DIR ?: '').trim()
                    def deployCredId = (env.AGENTDECK_DEPLOY_CRED_ID ?: '').trim()
                    def deployKnownHosts = (env.AGENTDECK_DEPLOY_KNOWN_HOSTS ?: '').trim()

                    def missing = []
                    if (!deployHost) missing << 'AGENTDECK_DEPLOY_HOST'
                    if (!deployPort) missing << 'AGENTDECK_DEPLOY_PORT'
                    if (!deployDir) missing << 'AGENTDECK_DEPLOY_DIR'
                    if (!deployCredId) missing << 'AGENTDECK_DEPLOY_CRED_ID'
                    if (!deployKnownHosts) missing << 'AGENTDECK_DEPLOY_KNOWN_HOSTS'
                    if (!missing.isEmpty()) {
                        error("Missing Jenkins environment variables: ${missing.join(', ')}")
                    }

                    withEnv([
                        "DEPLOY_HOST=${deployHost}",
                        "DEPLOY_PORT=${deployPort}",
                        "DEPLOY_DIR=${deployDir}",
                        "DEPLOY_KNOWN_HOSTS=${deployKnownHosts}",
                    ]) {
                        withCredentials([usernamePassword(
                            credentialsId: deployCredId,
                            usernameVariable: 'SSH_USER',
                            passwordVariable: 'SSHPASS'
                        )]) {
                            sh '''#!/usr/bin/env bash
                                set -euo pipefail
                                export SSHPASS
                                for tool in sshpass rsync ssh; do
                                    if ! command -v "${tool}" >/dev/null 2>&1; then
                                        echo "Missing ${tool} on Jenkins agent." >&2
                                        exit 1
                                    fi
                                done

                                KNOWN_HOSTS_FILE="$(mktemp)"
                                trap 'rm -f "${KNOWN_HOSTS_FILE}"' EXIT
                                chmod 600 "${KNOWN_HOSTS_FILE}"
                                printf '%s\n' "${DEPLOY_KNOWN_HOSTS}" > "${KNOWN_HOSTS_FILE}"

                                SSH_OPTS="-p ${DEPLOY_PORT} -o StrictHostKeyChecking=yes -o UserKnownHostsFile=${KNOWN_HOSTS_FILE} -o ConnectTimeout=15"

                                sshpass -e ssh ${SSH_OPTS} "${SSH_USER}@${DEPLOY_HOST}" "mkdir -p '${DEPLOY_DIR}'"

                                sshpass -e rsync -avz --delete \
                                    --exclude '.user.ini' \
                                    --exclude '.htaccess' \
                                    --exclude '.well-known/' \
                                    --exclude 'releases/' \
                                    -e "ssh ${SSH_OPTS}" \
                                    website/dist/ "${SSH_USER}@${DEPLOY_HOST}:${DEPLOY_DIR}/"
                            '''
                        }
                    }
                }
            }
        }
    }
}

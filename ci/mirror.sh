#!/usr/bin/env bash

REPO_PATH="${PROJECT_HOME}/cwcloud-api/"

cd "${REPO_PATH}" && git pull --rebase origin main || exit 1

# Every mirror is tried, and the job fails if one of them refused the push
status=0
for remote in github pgitlab; do
    git push -f "${remote}" main || status=1
done
exit "${status}"

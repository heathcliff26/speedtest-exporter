#!/bin/bash

set -e

base_dir="$(dirname "${BASH_SOURCE[0]}" | xargs realpath)/.."

export REPOSITORY="${REPOSITORY:-ghcr.io/heathcliff26}"
export TAG="${TAG:-latest}"
export SPEEDTEST_EXPORTER_NAMESPACE="${SPEEDTEST_EXPORTER_NAMESPACE:-speedtest-exporter}"

output_dir="${base_dir}/manifests/release"
deployment_file="${output_dir}/deployment.yaml"

if [[ "${RELEASE_VERSION}" != "" ]] && [[ "${TAG}" == "latest" ]]; then
    TAG="${RELEASE_VERSION}"
fi

[ ! -d "${output_dir}" ] && mkdir "${output_dir}"

echo "Creating manifest from helm chart"
cat > "${deployment_file}" <<EOF
---
apiVersion: v1
kind: Namespace
metadata:
EOF
echo "  name: ${SPEEDTEST_EXPORTER_NAMESPACE}" >> "${deployment_file}"

helm template "${base_dir}/manifests/helm" \
    --debug \
    --set fullnameOverride=speedtest-exporter \
    --set image.repository="${REPOSITORY}/speedtest-exporter" \
    --set image.tag="${TAG}" \
    --set servicemonitor.enabled=true \
    --name-template speedtest-exporter \
    --namespace "${SPEEDTEST_EXPORTER_NAMESPACE}" \
    | grep -v '# Source: speedtest-exporter/templates' \
    | grep -v 'helm.sh/chart: speedtest-exporter' \
    | grep -v 'app.kubernetes.io/managed-by: Helm' \
    | grep -v 'annotations:
[[:space:]]checksum/config:' \
    | sed "s/v0.0.0/${TAG}/g" \
    | sed '/^$/N;/^\n---$/s/^\n//' >> "${deployment_file}"

echo "Wrote manifests to ${output_dir}"

if [ "${TAG}" == "latest" ]; then
    echo "Tag is latest, syncing manifests with examples"
    cp "${output_dir}"/*.yaml "${base_dir}/examples/"
fi

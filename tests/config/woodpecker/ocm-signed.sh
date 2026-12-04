#!/usr/bin/env bash
set -euo pipefail

case "$1" in
certificates)
	dir=$2
	shift 2
	umask 077
	mkdir -p "$dir"
	ca_key=$(mktemp)
	trap 'rm -f "$ca_key"' EXIT
	openssl req -x509 -newkey rsa:2048 -nodes -days 2 -subj '/CN=OpenCloud OCM CI' \
		-addext 'basicConstraints=critical,CA:TRUE' -keyout "$ca_key" -out "$dir/ca.pem"
	for host in "$@"; do
		openssl req -new -newkey rsa:2048 -nodes -subj "/CN=$host" \
			-keyout "$dir/$host.key" -out "$dir/$host.csr"
		openssl x509 -req -days 2 -in "$dir/$host.csr" -CA "$dir/ca.pem" -CAkey "$ca_key" \
			-CAcreateserial -out "$dir/$host.pem" \
			-extfile <(printf 'subjectAltName=DNS:%s\nextendedKeyUsage=serverAuth\n' "$host")
		rm "$dir/$host.csr"
	done
	rm "$dir/ca.srl"
	;;
peer)
	authority=$2
	host=${authority%:*}
	port=${authority##*:}
	# Woodpecker assigns the detached Docker peer an address at startup.
	for ((attempt = 0; attempt < 30; attempt++)); do
		ips=$(getent ahostsv4 "$host" | awk '{print $1}' | sort -u) || true
		[[ -n "$ips" ]] && break
		sleep 1
	done
	if [[ -z "$ips" ]]; then
		echo "Could not resolve OCM CI peer $authority" >&2
		exit 1
	fi
	{
		printf 'ocmd:\n  notification_private_peers:\n    "%s":\n' "$authority"
		while IFS= read -r ip; do
			printf '      - "%s:%s"\n' "$ip" "$port"
		done <<< "$ips"
	} > "$OC_CONFIG_DIR/ocm.yaml"
	;;
*)
	echo "Expected certificates or peer" >&2
	exit 2
	;;
esac

#!/bin/sh
# Funda.app launcher: runs "funda app" with the data folder below. Apps
# do not start in your project folder or get your shell's environment, so
# the database and config live in one fixed place (override with
# FUNDA_HOME). Copy or symlink your funda.db and monitor.yaml there.
dir=$(cd "$(dirname "$0")" && pwd)
home=${FUNDA_HOME:-"$HOME/Library/Application Support/funda-cli"}
mkdir -p "$home" "$HOME/Library/Logs"
cd "$home" || exit 1
export FUNDA_DB=${FUNDA_DB:-"$home/funda.db"}
set -- app
for c in monitor.yaml monitor.yml monitor.json; do
	if [ -f "$home/$c" ]; then
		set -- app --config "$home/$c"
		break
	fi
done
exec "$dir/../Resources/bin/funda" "$@" >>"$HOME/Library/Logs/funda-app.log" 2>&1

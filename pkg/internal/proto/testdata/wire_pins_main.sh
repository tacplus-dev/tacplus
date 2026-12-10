#!/usr/bin/env bash
# Copyright (c) 2026 Jody Scott
# SPDX-License-Identifier: Apache-2.0
#
# From the repo root, run with python3 (protobuf) and protoc on PATH.
# Pass origin/main at the baseline, or omit it to reproduce after main advances.
set -euo pipefail
cd "$(git rev-parse --show-toplevel)"
ref=${1:-c43758ca}
if [[ $(git rev-parse "$ref^{commit}") != "$(git rev-parse c43758ca^{commit})" ]]; then
    echo "Expected baseline c43758ca, got $ref" >&2
    exit 1
fi
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
root="$tmp/pkg/proto"
mkdir -p "$root/sys" "$root/generated"
files=(sys/{configpush,accounting,query,spec}.proto)
for file in "${files[@]}"; do
    git show "$ref:pkg/proto/$file" > "$root/$file"
done
# Sys-only builds supply this empty imported type (writeMinimalGeneratedStubs).
echo 'syntax = "proto3"; package accounting_method; message AccountingMethod {}' > "$root/generated/accounting_method.proto"
protoc -I "$root" --descriptor_set_out="$tmp/main.pb" "${files[@]}"

python3 - "$tmp/main.pb" > "$tmp/pins" <<'PY'
import sys
from pathlib import Path
from google.protobuf import descriptor_pb2 as pb

pins = []

def reservations(desc, name, exclusive_end):
    for r in desc.reserved_range:
        pins.append(f"reserved {name}={r.start}..{r.end - exclusive_end}")
    for n in desc.reserved_name:
        pins.append(f'reserved {name}="{n}"')

def enum(desc, name):
    for v in desc.value:
        pins.append(f"enum {name}.{v.name}={v.number}")
    reservations(desc, name, 0)

def message(desc, name):
    maps = {f".{name}.{m.name}" for m in desc.nested_type if m.options.map_entry}
    for f in desc.field:
        kind = f.Type.Name(f.type).removeprefix("TYPE_").lower()
        if f.type_name:
            kind += " " + f.type_name.lstrip(".")
        if f.type_name in maps:
            kind = "map " + kind
        elif f.label == f.LABEL_REPEATED:
            kind = "repeated " + kind
        if f.HasField("oneof_index"):
            kind += " oneof " + desc.oneof_decl[f.oneof_index].name
        pins.append(f"msg {name}.{f.name}={f.number} # {kind}")
    reservations(desc, name, 1)
    for m in desc.nested_type:
        message(m, f"{name}.{m.name}")
    for e in desc.enum_type:
        enum(e, f"{name}.{e.name}")

for file in pb.FileDescriptorSet.FromString(Path(sys.argv[1]).read_bytes()).file:
    for m in file.message_type:
        if file.name != "sys/spec.proto" or m.name in ("RecordStoreAnnotation", "RpcAnnotation"):
            message(m, f"{file.package}.{m.name}")
    for e in file.enum_type:
        if file.name != "sys/spec.proto" or e.name == "RpcFlag":
            enum(e, f"{file.package}.{e.name}")
    if file.name == "sys/spec.proto":
        continue
    for service in file.service:
        for rpc in service.method:
            req = ("stream " if rpc.client_streaming else "") + rpc.input_type.lstrip(".")
            res = ("stream " if rpc.server_streaming else "") + rpc.output_type.lstrip(".")
            pins.append(f"rpc {file.package}.{service.name}.{rpc.name}({req})->{res}")

print("# Generated from origin/main c43758ca by wire_pins_main.sh using git show and protoc --descriptor_set_out.")
print(*sorted(pins), sep="\n")
PY
cp "$tmp/pins" pkg/internal/proto/testdata/wire_pins_main.txt

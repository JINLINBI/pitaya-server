#!/usr/bin/env python3
"""在 scaffold:* 标记块内挂载新业务服务（store / bootstrap / cmd/server / cmd/client）。"""

from __future__ import annotations

import argparse
import difflib
import re
import subprocess
import sys
from pathlib import Path


MARKER_RE = re.compile(
    r"(?P<indent>[ \t]*)// scaffold:(?P<name>[a-z0-9-]+):begin\n"
    r"(?P<body>.*?)"
    r"(?P=indent)// scaffold:(?P=name):end\n",
    re.DOTALL,
)


def fail(msg: str) -> None:
    print(f"错误: {msg}", file=sys.stderr)
    raise SystemExit(1)


def read(path: Path) -> str:
    if not path.is_file():
        fail(f"找不到文件 {path}")
    return path.read_text(encoding="utf-8")


def write(path: Path, text: str) -> None:
    path.write_text(text, encoding="utf-8")


def gofmt(paths: list[Path]) -> None:
    if not paths:
        return
    subprocess.run(["gofmt", "-w", *[str(p) for p in paths]], check=True)


def find_blocks(text: str, name: str) -> list[re.Match[str]]:
    return [m for m in MARKER_RE.finditer(text) if m.group("name") == name]


def ensure_block(text: str, name: str, path: Path) -> list[re.Match[str]]:
    blocks = find_blocks(text, name)
    if not blocks:
        fail(f"{path}: 缺少 // scaffold:{name}:begin/end 标记")
    return blocks


def normalize_line(line: str) -> str:
    """折叠空白，使 gofmt 对齐后的行仍能匹配。"""
    return " ".join(line.split())


def line_present(body: str, line: str) -> bool:
    needle = normalize_line(line)
    return any(normalize_line(ln) == needle for ln in body.splitlines())


def append_line_to_blocks(text: str, name: str, line: str, path: Path) -> tuple[str, bool]:
    """在每个 name 标记块末尾追加一行（已存在则跳过）。返回 (新文本, 是否有改动)。"""
    blocks = ensure_block(text, name, path)
    changed = False
    # 从后往前替换，避免偏移
    for m in reversed(blocks):
        body = m.group("body")
        if line_present(body, line):
            continue
        indent = m.group("indent")
        # 保持块内缩进：用 body 里非空行的缩进，否则用标记缩进 + 一制表/空格习惯
        inner = indent
        for ln in body.splitlines():
            if ln.strip():
                inner = ln[: len(ln) - len(ln.lstrip())]
                break
        new_body = body
        if new_body and not new_body.endswith("\n"):
            new_body += "\n"
        new_body += f"{inner}{line.lstrip()}\n"
        replacement = (
            f"{indent}// scaffold:{name}:begin\n"
            f"{new_body}"
            f"{indent}// scaffold:{name}:end\n"
        )
        text = text[: m.start()] + replacement + text[m.end() :]
        changed = True
    return text, changed


def append_snippet_to_blocks(text: str, name: str, snippet: str, path: Path, idempotent_key: str) -> tuple[str, bool]:
    """在每个 name 标记块末尾追加多行片段；若块内已含 idempotent_key 则跳过。"""
    blocks = ensure_block(text, name, path)
    changed = False
    for m in reversed(blocks):
        body = m.group("body")
        if idempotent_key in body:
            continue
        indent = m.group("indent")
        new_body = body
        if new_body and not new_body.endswith("\n"):
            new_body += "\n"
        # snippet 自带缩进（相对函数级）
        new_body += snippet
        if not new_body.endswith("\n"):
            new_body += "\n"
        replacement = (
            f"{indent}// scaffold:{name}:begin\n"
            f"{new_body}"
            f"{indent}// scaffold:{name}:end\n"
        )
        text = text[: m.start()] + replacement + text[m.end() :]
        changed = True
    return text, changed


def unify_diff(path: Path, before: str, after: str) -> str:
    return "".join(
        difflib.unified_diff(
            before.splitlines(keepends=True),
            after.splitlines(keepends=True),
            fromfile=str(path),
            tofile=str(path),
        )
    )


def imported_names(text: str) -> set[str]:
    """收集 import 块中的本地名（别名或路径最后一段）。"""
    names: set[str] = set()
    in_import = False
    for raw in text.splitlines():
        line = raw.strip()
        if line.startswith("import ("):
            in_import = True
            continue
        if not in_import:
            # 单行 import "path" / import alias "path"
            m = re.match(r'import\s+(?:(\w+)\s+)?"(?:[^"]*/)([^"/]+)"', line)
            if m:
                names.add(m.group(1) or m.group(2))
            continue
        if line == ")":
            in_import = False
            continue
        if not line or line.startswith("//"):
            continue
        m = re.match(r'(?:(\w+)\s+)?"(?:[^"]*/)([^"/]+)"', line)
        if m:
            names.add(m.group(1) or m.group(2))
    return names


# 挂载片段会写入的作用域里已有的短标识（包名若同名会遮蔽局部变量 / 参数）。
MOUNT_LOCAL_SHADOWS = frozenset(
    {
        "app",
        "builder",
        "cfg",
        "cluster",
        "err",
        "gdb",
        "hs",
        "jwt",
        "main",
        "mode",
        "p",
        "platform",
        "port",
        "settings",
        "sid",
        "st",
        "sv",
        "svtype",
    }
)

# Go 关键字 / 预声明（匹配脚手架 name 正则时仍可能踩中）。
GO_RESERVED = frozenset(
    {
        "any",
        "bool",
        "break",
        "byte",
        "case",
        "chan",
        "const",
        "continue",
        "default",
        "defer",
        "else",
        "error",
        "fallthrough",
        "false",
        "float32",
        "float64",
        "for",
        "func",
        "go",
        "goto",
        "if",
        "import",
        "int",
        "int32",
        "int64",
        "interface",
        "iota",
        "len",
        "make",
        "map",
        "new",
        "nil",
        "package",
        "panic",
        "range",
        "recover",
        "return",
        "select",
        "string",
        "struct",
        "switch",
        "true",
        "type",
        "uint",
        "uint64",
        "var",
    }
)


DOMAIN_IMPORT_RE = re.compile(r'internal/domain/([a-z][a-z0-9_]*)"')
SERVICE_IMPORT_RE = re.compile(r'internal/services/([a-z][a-z0-9_]*)"')


def same_service_progress(server: str, store: str, boot: str, name: str) -> bool:
    """仅凭目录名 name 专属痕迹判定同名续挂（不用 pkg，避免 quest_log/questlog 互误判）。"""
    if f'component.WithName("{name}")' in server:
        return True
    if f'internal/domain/{name}"' in store or f'internal/domain/{name}"' in boot:
        return True
    if f'internal/services/{name}"' in server:
        return True
    return False


def underscore_pkg_collisions(texts: list[str], name: str, pkg: str) -> list[str]:
    """已挂载 domain/services 目录在去掉下划线后与 pkg 相同，但目录名不同。"""
    found: list[str] = []
    seen: set[str] = set()
    for text in texts:
        for m in DOMAIN_IMPORT_RE.finditer(text):
            other = m.group(1)
            if other != name and other.replace("_", "") == pkg and other not in seen:
                seen.add(other)
                found.append(f"与已挂载 domain/{other} 包名冲突（均为 {pkg}）")
        for m in SERVICE_IMPORT_RE.finditer(text):
            other = m.group(1)
            if other != name and other.replace("_", "") == pkg and other not in seen:
                seen.add(other)
                found.append(f"与已挂载 services/{other} 包名冲突（均为 {pkg}）")
    return found


BUILTIN_BACKENDS = frozenset({"account", "connector", "room", "monolith", "standalone", "frontend"})
COLOCATED_SERVICES = frozenset({"mailbox", "friends", "inventory", "account", "room", "connector"})


def extra_backend_names(root: Path) -> set[str]:
    path = root / "internal/servertypes/types.go"
    text = read(path)
    names: set[str] = set()
    for m in find_blocks(text, "backend-types"):
        for hit in re.finditer(r'Name:\s*"([a-z][a-z0-9_]*)"', m.group("body")):
            names.add(hit.group(1))
    return names


def block_body(text: str, marker: str, path: Path) -> str:
    blocks = ensure_block(text, marker, path)
    return "\n".join(m.group("body") for m in blocks)


def pascal_from_name(name: str) -> str:
    return "".join(p[:1].upper() + p[1:] for p in name.split("_") if p)


def mounted_backend(root: Path, name: str, pascal: str) -> str | None:
    """若服务已挂到某 backend，返回 type 名；未挂载返回 None。"""
    client_path = root / "cmd/client/main.go"
    server_path = root / "cmd/server/main.go"
    client = read(client_path)
    server = read(server_path)
    indep = block_body(client, "independent-services", client_path)
    m = re.search(
        rf'\{{\s*"{re.escape(name)}"\s*,\s*"([a-z][a-z0-9_]*)"\s*\}}',
        indep,
    )
    if m:
        return m.group(1)
    colocated = block_body(client, "account-services", client_path)
    if line_present(colocated, f'"{name}",'):
        return "account"
    typed = block_body(server, "typed-handlers", server_path)
    hit = re.search(
        rf'if svType == "([a-z][a-z0-9_]*)" \{{\s*register{re.escape(pascal)}\(app, platform\)',
        typed,
    )
    if hit:
        return hit.group(1)
    account_handlers = block_body(server, "account-handlers", server_path)
    if f"register{pascal}(app, platform)" in account_handlers:
        return "account"
    extra_mono = block_body(server, "monolith-extra-handlers", server_path)
    if f"register{pascal}(app, platform)" in extra_mono:
        # 半截：已挂 monolith，独立 type 以 servertypes 或调用方为准；视为已独立挂载但 type 未知时返回空串以外
        extras = extra_backend_names(root)
        if name in extras:
            return name
        if len(extras) == 1:
            return next(iter(extras))
    return None


def service_route_names(root: Path) -> set[str]:
    client_path = root / "cmd/client/main.go"
    client = read(client_path)
    names = set(COLOCATED_SERVICES)
    colocated = block_body(client, "account-services", client_path)
    for ln in colocated.splitlines():
        m = re.fullmatch(r'\s*"([a-z][a-z0-9_]*)",\s*', ln)
        if m:
            names.add(m.group(1))
    indep = block_body(client, "independent-services", client_path)
    for m in re.finditer(r'\{\s*"([a-z][a-z0-9_]*)"\s*,\s*"([a-z][a-z0-9_]*)"\s*\}', indep):
        names.add(m.group(1))
    return names


def validate_backend_type(root: Path, name: str, backend_type: str) -> str:
    backend_type = backend_type.strip().lower()
    if not re.fullmatch(r"[a-z][a-z0-9_]*", backend_type):
        fail(f"--backend-type 须匹配 ^[a-z][a-z0-9_]*$ ，收到: {backend_type!r}")
    if backend_type in BUILTIN_BACKENDS and backend_type != "account":
        fail(f"--backend-type {backend_type!r} 为内置进程角色，不能作为独立业务 backend")
    extras = extra_backend_names(root)
    routes = service_route_names(root)
    if backend_type != "account" and backend_type in routes and backend_type not in extras:
        fail(f"--backend-type {backend_type!r} 与已有服务名冲突")
    if name in extras and backend_type != name:
        fail(f"服务名 {name!r} 已是独立 --type，不能挂到 {backend_type!r}")
    return backend_type


def check_collisions(root: Path, name: str, pkg: str, pascal: str, backend_type: str) -> None:
    """拒绝与挂载文件已有标识冲突的新服务名（同名续挂除外）。"""
    server_path = root / "cmd/server/main.go"
    store_path = root / "internal/store/store.go"
    boot_path = root / "internal/bootstrap/bootstrap.go"
    types_path = root / "internal/servertypes/types.go"
    server = read(server_path)
    store = read(store_path)
    boot = read(boot_path)
    types = read(types_path)

    backend_type = validate_backend_type(root, name, backend_type)
    mounted = mounted_backend(root, name, pascal)
    if mounted and mounted != backend_type:
        fail(f"服务 {name!r} 已挂在 --type {mounted}，不能改挂到 {backend_type}")

    # 关键字/遮蔽始终拒绝（即使误判续挂也不能放过）
    if pkg in GO_RESERVED or name in GO_RESERVED:
        fail(f"标识冲突: {pkg!r} 为 Go 关键字/预声明标识")
    if pkg in MOUNT_LOCAL_SHADOWS or name in MOUNT_LOCAL_SHADOWS:
        fail(f"标识冲突: {pkg!r} 会遮蔽挂载点局部变量/参数（如 app/st/gdb/p/err）")

    if same_service_progress(server, store, boot, name):
        return

    alias = import_alias(pkg)
    for label, text in (("cmd/server", server), ("store", store), ("bootstrap", boot)):
        if re.search(rf"\b{re.escape(alias)}\b", text):
            fail(f"标识冲突: {label} 已占用 import 别名 {alias!r}")

    problems: list[str] = []
    problems.extend(underscore_pkg_collisions([server, store, boot], name, pkg))

    if re.search(rf"\bfunc {re.escape(pkg)}Deps\(", server):
        problems.append(f"cmd/server 已有 func {pkg}Deps")
    if re.search(rf"\bfunc register{re.escape(pascal)}\(", server):
        problems.append(f"cmd/server 已有 func register{pascal}")
    if re.search(rf"(?m)^\s*{re.escape(pascal)}\s+", store) or re.search(
        rf"(?m)^\s*{re.escape(pascal)}\s+", boot
    ):
        problems.append(f"store/bootstrap 已有字段 {pascal}")
    if f'internal/domain/{name}"' in store or f'internal/domain/{name}"' in boot:
        problems.append(f"已 import domain/{name}")
    if f'internal/services/{name}"' in server:
        problems.append(f"已 import services/{name}")

    for label, text in (
        ("cmd/server", server),
        ("store", store),
        ("bootstrap", boot),
        ("servertypes", types),
    ):
        if pkg in imported_names(text) - scaffold_aliases(text):
            problems.append(f"{label} 的 import 本地名已占用 {pkg!r}")

    if problems:
        fail(
            "标识冲突，请换服务名：\n  - "
            + "\n  - ".join(problems)
            + f"\n（生成标识: pkg={pkg}, pascal={pascal}, deps={pkg}Deps, register=register{pascal}）"
        )


def import_alias(pkg: str) -> str:
    """挂载文件里脚手架包的 import 别名，避免被挂载点局部变量遮蔽。"""
    return f"{pkg}svc"


SCAFFOLD_ALIAS_RE = re.compile(
    r'(?m)^[ \t]*(\w+)[ \t]+"github\.com/JINLINBI/pitaya-server/internal/(?:domain|services)/([a-z][a-z0-9_]*)"'
)


def scaffold_aliases(text: str) -> set[str]:
    """已挂载脚手架服务的 <pkg>svc 别名。新服务自身也用别名，所以包名与这些别名同名不会冲突。"""
    aliases: set[str] = set()
    for m in SCAFFOLD_ALIAS_RE.finditer(text):
        alias, other = m.group(1), m.group(2)
        if alias == import_alias(other.replace("_", "")):
            aliases.add(alias)
    return aliases


def add_import(text: str, marker: str, kind: str, name: str, pkg: str, path: Path) -> tuple[str, bool]:
    """以别名 import 脚手架包；旧的无别名 import 会被改写成别名。"""
    alias = import_alias(pkg)
    target = f'"github.com/JINLINBI/pitaya-server/internal/{kind}/{name}"'
    legacy = re.compile(rf"(?m)^([ \t]*){re.escape(target)}$")
    if legacy.search(text):
        text = legacy.sub(rf"\g<1>{alias} {target}", text)
        members = "Repository|Item|NewRepository|Service|NewService|Deps|New|AttachFrontendLeaveHook|AddStickyRoute"
        text = re.sub(rf"(?<![\w.]){re.escape(pkg)}\.(?=(?:{members})\b)", f"{alias}.", text)
        return text, True
    return append_line_to_blocks(text, marker, f"{alias} {target}", path)


def wire_store(root: Path, name: str, pkg: str, pascal: str) -> tuple[Path, str, str, bool]:
    path = root / "internal/store/store.go"
    before = read(path)
    text = before
    any_changed = False
    alias = import_alias(pkg)

    text, ch = add_import(text, "domain-imports", "domain", name, pkg, path)
    any_changed |= ch

    text, ch = append_line_to_blocks(text, "repo-fields", f"{pascal} *{alias}.Repository", path)
    any_changed |= ch

    text, ch = append_line_to_blocks(text, "models", f"&{alias}.Item{{}},", path)
    any_changed |= ch

    text, ch = append_line_to_blocks(text, "repos", f"{pascal}: {alias}.NewRepository(gdb),", path)
    any_changed |= ch

    return path, before, text, any_changed


def wire_bootstrap(root: Path, name: str, pkg: str, pascal: str) -> tuple[Path, str, str, bool]:
    path = root / "internal/bootstrap/bootstrap.go"
    before = read(path)
    text = before
    any_changed = False
    alias = import_alias(pkg)

    text, ch = add_import(text, "domain-imports", "domain", name, pkg, path)
    any_changed |= ch

    text, ch = append_line_to_blocks(text, "services", f"{pascal} *{alias}.Service", path)
    any_changed |= ch

    boot_snippet = (
        f'\t\tif p.ModuleOn("{name}") {{\n'
        f"\t\t\tp.{pascal} = {alias}.NewService(st.{pascal}, cfg.Get)\n"
        f"\t\t}}\n"
    )
    text, ch = append_snippet_to_blocks(
        text,
        "new-service",
        boot_snippet,
        path,
        f'p.ModuleOn("{name}")',
    )
    any_changed |= ch

    return path, before, text, any_changed


def wire_server(root: Path, name: str, pkg: str, pascal: str, backend_type: str) -> tuple[Path, str, str, bool]:
    path = root / "cmd/server/main.go"
    before = read(path)
    text = before
    any_changed = False
    alias = import_alias(pkg)

    text, ch = add_import(text, "service-imports", "services", name, pkg, path)
    any_changed |= ch

    deps_fn = f"{pkg}Deps"
    deps_snippet = (
        f"func {deps_fn}(p *bootstrap.Platform) {alias}.Deps {{\n"
        f"\treturn {alias}.Deps{{{pascal}: p.{pascal}}}\n"
        f"}}\n\n"
    )
    text, ch = append_snippet_to_blocks(text, "deps", deps_snippet, path, f"func {deps_fn}(")
    any_changed |= ch

    if backend_type == "account":
        text, ch = append_line_to_blocks(text, "account-handlers", f"register{pascal}(app, platform)", path)
        any_changed |= ch
    else:
        text, ch = append_line_to_blocks(
            text, "monolith-extra-handlers", f"register{pascal}(app, platform)", path
        )
        any_changed |= ch
        typed_snippet = (
            f'\tif svType == "{backend_type}" {{\n'
            f"\t\tregister{pascal}(app, platform)\n"
            f"\t}}\n"
        )
        text, ch = append_snippet_to_blocks(
            text, "typed-handlers", typed_snippet, path, f'register{pascal}(app, platform)'
        )
        any_changed |= ch

    reg_snippet = (
        f"func register{pascal}(app pitaya.Pitaya, platform *bootstrap.Platform) {{\n"
        f'\tif !platform.ModuleOn("{name}") {{\n'
        f"\t\treturn\n"
        f"\t}}\n"
        f"\th := {alias}.New({deps_fn}(platform))\n"
        f"\tapp.Register(h,\n"
        f'\t\tcomponent.WithName("{name}"),\n'
        f"\t\tcomponent.WithNameFunc(strings.ToLower),\n"
        f"\t)\n"
        f"}}\n\n"
    )
    text, ch = append_snippet_to_blocks(
        text, "register-funcs", reg_snippet, path, f"func register{pascal}("
    )
    any_changed |= ch

    return path, before, text, any_changed


def wire_client(root: Path, name: str, backend_type: str) -> tuple[Path, str, str, bool]:
    path = root / "cmd/client/main.go"
    before = read(path)
    if backend_type == "account":
        text, ch = append_line_to_blocks(text := before, "account-services", f'"{name}",', path)
        return path, before, text, ch
    text, ch = append_line_to_blocks(
        before, "independent-services", f'{{"{name}", "{backend_type}"}},', path
    )
    return path, before, text, ch


def wire_server_group(root: Path, name: str, pkg: str, pascal: str, backend_type: str) -> tuple[Path, str, str, bool]:
    path = root / "cmd/server/main.go"
    before = read(path)
    text = before
    any_changed = False
    alias = import_alias(pkg)

    text, ch = add_import(text, "service-imports", "services", name, pkg, path)
    any_changed |= ch

    text, ch = append_line_to_blocks(
        text, "monolith-extra-handlers", f"register{pascal}(app, platform)", path
    )
    any_changed |= ch
    typed_snippet = (
        f'\tif svType == "{backend_type}" {{\n'
        f"\t\tregister{pascal}(app, platform)\n"
        f"\t}}\n"
    )
    text, ch = append_snippet_to_blocks(
        text, "typed-handlers", typed_snippet, path, f"register{pascal}(app, platform)"
    )
    any_changed |= ch

    leave_snippet = (
        f'\tif platform.ModuleOn("{name}") {{\n'
        f"\t\t{alias}.AttachFrontendLeaveHook(builder.SessionPool, &app)\n"
        f"\t}}\n"
    )
    text, ch = append_snippet_to_blocks(
        text, "frontend-leave", leave_snippet, path, f'platform.ModuleOn("{name}")'
    )
    any_changed |= ch

    sticky_snippet = (
        f'\tif platform.ModuleOn("{name}") {{\n'
        f"\t\tif err := {alias}.AddStickyRoute(app); err != nil {{\n"
        f'\t\t\tlog.Fatalf("{name} sticky route: %v", err)\n'
        f"\t\t}}\n"
        f"\t}}\n"
    )
    text, ch = append_snippet_to_blocks(
        text, "frontend-sticky", sticky_snippet, path, f"{alias}.AddStickyRoute(app)"
    )
    any_changed |= ch

    deps_go = root / "internal/services" / name / "deps.go"
    if deps_go.is_file() and re.search(r"\bCfg\s+func\(\) \*gencfg\.Tables", read(deps_go)):
        # 局部名含大写字母，不会遮蔽全小写的服务包名。
        new_handler = (
            f'\tgroupDeps := {alias}.Deps{{App: app, FrontendType: "connector"}}\n'
            f"\tif platform != nil && platform.Cfg != nil {{\n"
            f"\t\tgroupDeps.Cfg = platform.Cfg.Get\n"
            f"\t}}\n"
            f"\th := {alias}.New(groupDeps)\n"
        )
    else:
        new_handler = f'\th := {alias}.New({alias}.Deps{{App: app, FrontendType: "connector"}})\n'

    reg_snippet = (
        f"func register{pascal}(app pitaya.Pitaya, platform *bootstrap.Platform) {{\n"
        f'\tif !platform.ModuleOn("{name}") {{\n'
        f"\t\treturn\n"
        f"\t}}\n"
        f"{new_handler}"
        f"\tapp.Register(h,\n"
        f'\t\tcomponent.WithName("{name}"),\n'
        f"\t\tcomponent.WithNameFunc(strings.ToLower),\n"
        f"\t)\n"
        f"}}\n\n"
    )
    text, ch = append_snippet_to_blocks(
        text, "register-funcs", reg_snippet, path, f"func register{pascal}("
    )
    any_changed |= ch

    return path, before, text, any_changed


def wire_modules(root: Path, name: str, host: str) -> tuple[Path, str, str, bool]:
    path = root / "internal/modules/extra.go"
    before = read(path)
    text, ch = append_line_to_blocks(
        before, "modules", f'{{Name: "{name}", Host: "{host}"}},', path
    )
    return path, before, text, ch


def wire_servertypes(root: Path, backend_type: str, need_db: bool = True) -> tuple[Path, str, str, bool]:
    path = root / "internal/servertypes/types.go"
    before = read(path)
    if backend_type == "account":
        return path, before, before, False
    blocks = find_blocks(before, "backend-types")
    flag = "true" if need_db else "false"
    if blocks and f'Name: "{backend_type}"' in blocks[0].group("body"):
        return path, before, before, False
    text, ch = append_line_to_blocks(
        before,
        "backend-types",
        f'{{Name: "{backend_type}", NeedDB: {flag}}},',
        path,
    )
    return path, before, text, ch


def check_luban(root: Path, pkg: str, pascal: str) -> None:
    """确认新 Luban 表不会覆盖已有表或标识。"""
    cfg_dir = root / "gen/cfg"
    for path in (
        cfg_dir / f"Tb{pascal}.go",
        cfg_dir / f"tb{pkg}_test.go",
        root / "data/cfg" / f"tb{pkg}.json",
    ):
        if path.exists():
            fail(f"Luban 表冲突: 已存在 {path.relative_to(root)}")
    idents = [f"{pascal}Config", f"{pascal}Table", f"Tb{pascal}", f"load{pascal}"]
    for path in sorted(cfg_dir.glob("*.go")):
        text = read(path)
        for ident in idents:
            if re.search(rf"\b{re.escape(ident)}\b", text):
                fail(f"Luban 表冲突: {path.relative_to(root)} 已有标识 {ident}")
        if f'"tb{pkg}"' in text:
            fail(f"Luban 表冲突: {path.relative_to(root)} 已加载 tb{pkg}")
    for rel, markers in (
        ("gen/cfg/Tables.go", ["tables"]),
        ("gen/cfg/load.go", ["module-tables", "load-tables"]),
        ("gen/cfg/validate.go", ["summary"]),
    ):
        path = root / rel
        text = read(path)
        for marker in markers:
            ensure_block(text, marker, path)


def wire_luban(root: Path, name: str, pkg: str, pascal: str) -> None:
    """把脚手架生成的 Luban 表接入 gen/cfg 聚合加载。"""
    tables = root / "gen/cfg/Tables.go"
    text, _ = append_line_to_blocks(read(tables), "tables", f"Tb{pascal} *{pascal}Table", tables)
    write(tables, text)

    load = root / "gen/cfg/load.go"
    text, _ = append_line_to_blocks(read(load), "module-tables", f'"tb{pkg}": "{name}",', load)
    text, _ = append_snippet_to_blocks(
        text,
        "load-tables",
        f"\tif err := load{pascal}(loader, tables); err != nil {{\n\t\treturn nil, err\n\t}}\n",
        load,
        f"load{pascal}(",
    )
    write(load, text)

    validate = root / "gen/cfg/validate.go"
    text, _ = append_snippet_to_blocks(
        read(validate),
        "summary",
        f"\tif t.Tb{pascal} != nil {{\n\t\tout[\"{name}_count\"] = int32(t.Tb{pascal}.Len())\n\t}}\n",
        validate,
        f"t.Tb{pascal} ",
    )
    write(validate, text)
    gofmt([tables, load, validate])


def main() -> None:
    ap = argparse.ArgumentParser(description="脚手架：挂载业务服务到 store/bootstrap/cmd")
    ap.add_argument(
        "mode",
        choices=["apply", "dry-run", "check", "luban-check", "luban"],
        help="apply 写盘；dry-run 只打印 diff；check 只校验挂载；luban-check/luban 检查并接入 Luban 表",
    )
    ap.add_argument("--root", required=True, help="仓库根目录")
    ap.add_argument("--name", required=True, help="服务名（目录名，可含下划线）")
    ap.add_argument("--pkg", required=True, help="Go 包名")
    ap.add_argument("--pascal", required=True, help="导出类型前缀")
    ap.add_argument(
        "--backend-type",
        default="account",
        help="挂载的集群 backend --type；默认 account（同进程）",
    )
    ap.add_argument(
        "--kind",
        default="db",
        choices=["db", "group"],
        help="db=需库业务（默认挂 account）；group=room 风格 Group/sticky（独立 --type，NeedDB=false）",
    )
    args = ap.parse_args()

    root = Path(args.root).resolve()
    name, pkg, pascal = args.name, args.pkg, args.pascal
    kind = args.kind
    backend_type = args.backend_type
    if kind == "group" and backend_type == "account":
        backend_type = name
    if kind == "group" and backend_type == "account":
        fail("--kind group 不能挂到 account")
    if args.mode == "luban":
        wire_luban(root, name, pkg, pascal)
        return
    backend_type = validate_backend_type(root, name, backend_type)

    check_collisions(root, name, pkg, pascal, backend_type)
    if args.mode == "luban-check":
        check_luban(root, pkg, pascal)

    if kind == "group":
        results = [
            wire_server_group(root, name, pkg, pascal, backend_type),
            wire_client(root, name, backend_type),
            wire_servertypes(root, backend_type, need_db=False),
            wire_modules(root, name, backend_type),
        ]
    else:
        results = [
            wire_store(root, name, pkg, pascal),
            wire_bootstrap(root, name, pkg, pascal),
            wire_server(root, name, pkg, pascal, backend_type),
            wire_client(root, name, backend_type),
            wire_servertypes(root, backend_type, need_db=True),
            wire_modules(root, name, backend_type),
        ]

    if args.mode in ("check", "luban-check"):
        return

    any_changed = False
    written: list[Path] = []
    for path, before, after, changed in results:
        if not changed:
            print(f"= 已挂载（跳过）: {path.relative_to(root)}")
            continue
        any_changed = True
        diff = unify_diff(path.relative_to(root), before, after)
        if args.mode == "dry-run":
            print(diff or f"(no textual diff?) {path}")
        else:
            write(path, after)
            written.append(path)
            print(f"+ 已改: {path.relative_to(root)}")

    if args.mode == "apply" and written:
        gofmt(written)
        print("gofmt 已格式化挂载文件")

    if not any_changed:
        print("挂载无变更（可能已存在）")
        raise SystemExit(0)


if __name__ == "__main__":
    main()

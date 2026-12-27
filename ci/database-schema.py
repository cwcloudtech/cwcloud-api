#!/usr/bin/env python3
"""Generates img/database_schema.png from the migrations: they're applied by Flyway on a
throwaway Postgres, whose schema is then drawn by Graphviz. Run it after every new
migration (it only needs docker and python): ./ci/database-schema.py"""

import html
import os
import subprocess
import time
import uuid

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
OUTPUT = os.path.join(ROOT, "img", "database_schema.png")
RUN_ID = f"cwcloud-schema-{uuid.uuid4().hex[:8]}"

#? a table which isn't listed here is drawn in "Other"
DOMAINS = {
    "Users, security and settings": ("#e5e7eb", ["user", "mfa", "api_keys", "access", "ip_address", "ip_address_user", "audit_log", "app_setting", "api_tenant", "api_tenant_share"]),
    "Deployments (daasapi, k8sapi)": ("#60a5fa", ["environment", "project", "instance", "consumption", "bucket", "registry", "k8s_kubeconfig_files", "k8s_cluster", "k8s_deployment"]),
    "AI (cwaiapi)": ("#38bdf8", ["ai_subscription", "ai_adapter", "ai_adapter_share", "ai_mcp_server", "ai_mcp_server_share", "ai_mcp_server_activation", "ai_code_harnest_key", "ai_code_harnest_key_share", "ai_code_harnest_runner", "prompt_list", "prompt", "prompt_usage"]),
    "Functions (faasapi)": ("#f59e0b", ["faas_function", "faas_invocation", "faas_execution_trace", "faas_trigger"]),
    "IoT (iotapi)": ("#4ade80", ["object_type", "device", "data", "numeric_data", "string_data"]),
    "Monitoring, storage and emails (monitorapi, storageapi, emailapi)": ("#fb923c", ["monitor", "storage_kv", "contact_form", "email_usage", "email_list", "email_subscriber", "email_list_member", "email_campaign", "email_campaign_queue", "email_campaign_attachment", "email_campaign_settings"]),
    "Billing and contracts (billable)": ("#f472b6", ["invoice", "voucher", "registered_voucher", "contract"]),
    "Support": ("#c084fc", ["support_ticket", "support_change_status_log", "support_ticket_attachment"]),
}

#? relations of the old tables, which have no foreign key
LOGICAL_RELATIONS = {
    "instance_id": "instance", "environment_id": "environment", "project_id": "project", "voucher_id": "voucher",
    "ticket_id": "support_ticket", "invocation_id": "faas_invocation", "user_id": "user", "userid": "user", "owner_id": "user",
}


def docker(*args, stdin = None, check = True):
    return subprocess.run(["docker", *args], input = stdin, capture_output = True, check = check).stdout


def query(sql):
    out = docker("exec", RUN_ID, "psql", "-U", "postgres", "-At", "-F", "|", "-c", sql).decode()
    return [line.split("|") for line in out.splitlines()]


def read_schema():
    docker("network", "create", RUN_ID)
    try:
        docker("run", "-d", "--rm", "--name", RUN_ID, "--network", RUN_ID, "-e", "POSTGRES_HOST_AUTH_METHOD=trust", "postgres:15-alpine")
        for _ in range(60):
            #? over TCP: the init phase of the image only listens on the socket
            if subprocess.run(["docker", "exec", RUN_ID, "pg_isready", "-h", "127.0.0.1"], capture_output = True, check = False).returncode == 0:
                break
            time.sleep(1)
        docker("run", "--rm", "--network", RUN_ID, "-v", f"{ROOT}/src/migrations:/flyway/sql:ro", "flyway/flyway:7.15.0",
               "-mixed=true", f"-url=jdbc:postgresql://{RUN_ID}:5432/postgres", "-user=postgres", "-password=unused", "migrate")
        columns = query("SELECT table_name, column_name, udt_name FROM information_schema.columns WHERE table_schema = 'public' AND table_name <> 'flyway_schema_history' ORDER BY table_name, ordinal_position")
        keys = query("""SELECT c.contype, t.relname, a.attname, f.relname FROM pg_constraint c JOIN pg_class t ON t.oid = c.conrelid
            JOIN pg_attribute a ON a.attrelid = c.conrelid AND a.attnum = ANY(c.conkey) LEFT JOIN pg_class f ON f.oid = c.confrelid
            WHERE c.contype IN ('p', 'f') AND c.connamespace = 'public'::regnamespace""")
        version = query("SELECT version FROM flyway_schema_history WHERE version IS NOT NULL ORDER BY installed_rank DESC LIMIT 1")[0][0]
    finally:
        docker("rm", "-f", RUN_ID, check = False)
        docker("network", "rm", RUN_ID, check = False)
    return columns, keys, version


def build_dot(columns, keys):
    tables = {}
    for table, column, kind in columns:
        tables.setdefault(table, []).append((column, kind))
    primary = {(t, c) for k, t, c, _ in keys if k == "p"}
    relations = {(t, c): (target, "solid") for k, t, c, target in keys if k == "f"}
    for table, table_columns in tables.items():
        for column, _ in table_columns:
            target = LOGICAL_RELATIONS.get(column)
            if target in tables and target != table:
                relations.setdefault((table, column), (target, "dashed"))

    listed = {t for _, names in DOMAINS.values() for t in names}
    domains = {**DOMAINS, "Other": ("#9ca3af", sorted(set(tables) - listed))}
    graphs = []
    for index, (title, (color, names)) in enumerate(domains.items()):
        names = [n for n in names if n in tables]
        if not names:
            continue
        lines = [f'digraph g{index} {{ graph [rankdir=LR, nodesep=0.25, ranksep=0.7, fontname="DejaVu Sans"]; node [shape=plain, fontname="DejaVu Sans", fontsize=11, fontcolor="#e5e7eb"];',
                 f'subgraph cluster_{index} {{ label="{title}"; fontsize=18; fontcolor="{color}"; color="{color}"; style="dashed,rounded"; margin=18;']
        for name in names:
            rows = [f'<TR><TD COLSPAN="2" BGCOLOR="{color}"><FONT COLOR="#111111"><B>{html.escape(name)}</B></FONT></TD></TR>']
            for column, kind in tables[name]:
                label = html.escape(column)
                if (name, column) in primary:
                    label = f"<B><U>{label}</U></B>"
                relation = relations.get((name, column))
                detail = f'<FONT COLOR="{color}">→ {relation[0]}</FONT>' if relation else f'<FONT COLOR="#9ca3af">{kind}</FONT>'
                rows.append(f'<TR><TD ALIGN="LEFT" PORT="{column}">{label}</TD><TD ALIGN="LEFT">{detail}</TD></TR>')
            lines.append(f'"{name}" [label=<<TABLE BORDER="1" CELLBORDER="0" CELLSPACING="0" CELLPADDING="3" COLOR="{color}" BGCOLOR="#1c1c1c">{"".join(rows)}</TABLE>>];')
        lines.append("}")
        for (table, column), (target, style) in sorted(relations.items()):
            #? no arrow across the domains, nearly every table would have one to user: the column names its target
            if table in names and target in names:
                lines.append(f'"{target}" -> "{table}":"{column}" [dir=back, arrowtail=normal, style={style}, color="{color}"];')
        lines.append("}")
        graphs.append("\n".join(lines))
    return "\n".join(graphs)


def render(dot, version):
    title = f"CWCloud API database (migration V{version})"
    legend = "underlined: primary key, → referenced table, solid arrow: foreign key, dashed arrow: relation without foreign key"
    attributes = {"bgcolor": "#111111", "pad": "0.4", "labelloc": "t", "fontname": "DejaVu Sans", "fontsize": "24", "fontcolor": "#e5e7eb", "label": f"{title}\\n{legend}\\n "}
    command = "apk add -q --no-cache graphviz font-dejavu >&2 && dot | gvpack -array_tl3 -m24 " \
        + " ".join(f"'-G{name}={value}'" for name, value in attributes.items()) + " | neato -n2 -Tpng"
    proxies = [arg for name in ("HTTP_PROXY", "HTTPS_PROXY") for arg in ("-e", f"{name}=", "-e", f"{name.lower()}=")]
    result = subprocess.run(["docker", "run", "--rm", "-i", *proxies, "alpine:3.22", "sh", "-c", command], input = dot.encode(), capture_output = True, check = False)
    if result.returncode != 0 or not result.stdout.startswith(b"\x89PNG"):
        raise SystemExit(result.stderr.decode())
    with open(OUTPUT, "wb") as f:
        f.write(result.stdout)


if __name__ == "__main__":
    schema_columns, schema_keys, schema_version = read_schema()
    render(build_dot(schema_columns, schema_keys), schema_version)
    print(f"{OUTPUT}: {len({c[0] for c in schema_columns})} tables, V{schema_version}")

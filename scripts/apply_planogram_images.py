#!/usr/bin/env python3
"""
Safe migration script to apply Planogram codes & real PNG image URLs to BMart SQLite/Turso DBs.

Modes:
  1) Dev preview seed (copies 133 active products from backup DB into dev SQLite and/or Turso Dev):
     python scripts/apply_planogram_images.py \
       --seed-from-backup ymb_mart_backup_2026-12-29T11-48-03.db \
       --sqlite ymb-mart.db \
       --turso-config config.json

  2) Safe production patch (updates ONLY planogram and image_url by sku/barcode+name;
     NEVER touches price, cost, stock, or name!):
     python scripts/apply_planogram_images.py \
       --sqlite path/to/prod/ymb-mart.db

     (For Turso Production URL, requires explicit --allow-prod flag.)
"""

import argparse
import json
import os
import sqlite3
import sys
import urllib.error
import urllib.request

DEFAULT_MANIFEST = os.path.join(os.path.dirname(os.path.abspath(__file__)), "catalog_planogram_manifest.json")


def turso_http_url(libsql_url: str) -> str:
    u = libsql_url.strip().rstrip("/")
    if u.startswith("libsql://"):
        u = "https://" + u[len("libsql://"):]
    return u + "/v2/pipeline"


def sql_arg(val):
    if val is None:
        return {"type": "null"}
    if isinstance(val, int):
        return {"type": "integer", "value": str(val)}
    if isinstance(val, float):
        return {"type": "float", "value": val}
    return {"type": "text", "value": str(val)}


def turso_exec_batch(pipeline_url: str, token: str, statements: list):
    """Execute a batch of (sql, args) via Turso Hrana v2 pipeline."""
    requests = []
    for sql, args in statements:
        stmt = {"sql": sql}
        if args:
            stmt["args"] = [sql_arg(a) for a in args]
        requests.append({"type": "execute", "stmt": stmt})
    requests.append({"type": "close"})

    payload = json.dumps({"requests": requests}).encode("utf-8")
    req = urllib.request.Request(
        pipeline_url,
        data=payload,
        method="POST",
        headers={
            "Authorization": f"Bearer {token.strip()}",
            "Content-Type": "application/json",
            "User-Agent": "BMart-Migration/1.0",
        },
    )
    with urllib.request.urlopen(req, timeout=60) as r:
        data = json.loads(r.read().decode("utf-8"))
    results = []
    for res in data.get("results", []):
        if res.get("type") == "error":
            err_msg = (res.get("error") or {}).get("message", str(res))
            results.append({"error": err_msg})
        elif res.get("type") == "ok":
            results.append(res.get("response", {}).get("result", {}))
    return results


def load_backup_products(backup_path: str):
    conn = sqlite3.connect(backup_path)
    conn.row_factory = sqlite3.Row
    rows = conn.execute("SELECT * FROM products WHERE active = 1 ORDER BY id").fetchall()
    conn.close()
    return [dict(r) for r in rows]


def ensure_sqlite_planogram_col(conn: sqlite3.Connection):
    cols = {row[1] for row in conn.execute("PRAGMA table_info(products)").fetchall()}
    if "planogram" not in cols:
        conn.execute("ALTER TABLE products ADD COLUMN planogram TEXT DEFAULT ''")
    if "image_url" not in cols:
        conn.execute("ALTER TABLE products ADD COLUMN image_url TEXT DEFAULT ''")


def apply_sqlite(sqlite_path: str, manifest_by_sku: dict, seed_rows: list | None):
    conn = sqlite3.connect(sqlite_path)
    conn.execute("PRAGMA busy_timeout = 5000")
    ensure_sqlite_planogram_col(conn)

    if seed_rows is not None:
        # DEV preview only: clear dummy products safely if no foreign key blocks, upsert backup rows
        conn.execute("PRAGMA foreign_keys = OFF")
        conn.execute("DELETE FROM products")
        conn.execute("DELETE FROM sqlite_sequence WHERE name='products'")
        inserted = 0
        for row in seed_rows:
            m = manifest_by_sku.get(row["sku"], {})
            plano = m.get("planogram", "")
            img_url = m.get("image_url", "") if m.get("has_image", True) else ""
            conn.execute(
                """INSERT INTO products (
                    id, sku, planogram, name, description, price, cost, category,
                    stock, reserved_stock, min_stock, unit, barcode,
                    promo_price, promo_active, tax_rate, active, image_url, sync_status
                ) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,'pending')""",
                (
                    row["id"],
                    row["sku"],
                    plano,
                    row["name"],
                    row.get("description") or "",
                    row.get("price") or 0,
                    row.get("cost") or 0,
                    row.get("category") or "Lainnya",
                    row.get("stock") or 0,
                    row.get("reserved_stock") or 0,
                    row.get("min_stock") or 0,
                    row.get("unit") or "pcs",
                    row.get("barcode") or "",
                    row.get("promo_price") or 0,
                    row.get("promo_active") or 0,
                    row.get("tax_rate") if row.get("tax_rate") is not None else -1,
                    1,
                    img_url,
                ),
            )
            inserted += 1
        conn.execute("PRAGMA foreign_keys = ON")
        conn.commit()
        print(f"[SQLite SEED] {sqlite_path}: inserted {inserted} active products from backup with planogram + image_url.")
    else:
        updated = 0
        not_found = []
        for sku, m in manifest_by_sku.items():
            plano = m.get("planogram", "")
            img_url = m.get("image_url", "")
            cur = conn.execute(
                "UPDATE products SET planogram=?, image_url=?, sync_status='pending' WHERE sku=?",
                (plano, img_url, sku),
            )
            if cur.rowcount == 0 and m.get("barcode"):
                cur = conn.execute(
                    "UPDATE products SET planogram=?, image_url=?, sync_status='pending' WHERE barcode=? AND name=?",
                    (plano, img_url, m["barcode"], m["name"]),
                )
            if cur.rowcount > 0:
                updated += cur.rowcount
            else:
                not_found.append((sku, m["name"]))
        conn.commit()
        print(f"[SQLite PATCH] {sqlite_path}: updated {updated} rows (prices/cost/stock untouched). Missing={len(not_found)}")
        for nf in not_found[:10]:
            print("  NOT FOUND:", nf)

    # Verification summary
    total, with_plano, with_img = conn.execute(
        "SELECT COUNT(*), SUM(CASE WHEN COALESCE(planogram,'') != '' THEN 1 ELSE 0 END), "
        "SUM(CASE WHEN COALESCE(image_url,'') != '' THEN 1 ELSE 0 END) FROM products WHERE active=1"
    ).fetchone()
    conn.close()
    print(f"[SQLite CHECK] active={total}, with_planogram={with_plano}, with_image_url={with_img}")


def apply_turso(config_path: str, manifest_by_sku: dict, seed_rows: list | None, allow_prod: bool):
    with open(config_path, "r", encoding="utf-8") as f:
        cfg = json.load(f)
    raw_url = (cfg.get("turso_url") or "").strip()
    token = (cfg.get("turso_token") or "").strip()
    if not raw_url or not token:
        raise RuntimeError(f"Missing turso_url/turso_token in {config_path}")

    is_dev = "dev" in raw_url.lower()
    if not is_dev and not allow_prod:
        raise RuntimeError(
            f"SAFETY STOP: Turso URL ({raw_url}) does NOT look like a dev DB! "
            "Pass --allow-prod only after explicit user approval."
        )

    pipeline_url = turso_http_url(raw_url)
    print(f"[Turso] Target: {raw_url} ({'DEV' if is_dev else 'PROD'})")

    # Ensure columns exist (ignore duplicate-column error)
    for ddl in (
        "ALTER TABLE products ADD COLUMN planogram TEXT DEFAULT ''",
        "ALTER TABLE products ADD COLUMN image_url TEXT DEFAULT ''",
        "ALTER TABLE products ADD COLUMN reserved_stock INTEGER DEFAULT 0",
    ):
        res = turso_exec_batch(pipeline_url, token, [(ddl, [])])
        if res and "error" in res[0] and "duplicate column" not in res[0]["error"].lower():
            print(f"  [DDL note] {ddl}: {res[0]['error']}")

    if seed_rows is not None:
        turso_exec_batch(
            pipeline_url,
            token,
            [
                ("PRAGMA foreign_keys = OFF", []),
                ("DELETE FROM products", []),
            ],
        )
        chunk_size = 10
        inserted = 0
        for i in range(0, len(seed_rows), chunk_size):
            batch = []
            for row in seed_rows[i : i + chunk_size]:
                m = manifest_by_sku.get(row["sku"], {})
                plano = m.get("planogram", "")
                img_url = m.get("image_url", "")
                batch.append(
                    (
                        """INSERT OR REPLACE INTO products (
                            id, sku, planogram, name, description, price, cost, category,
                            stock, reserved_stock, min_stock, unit, barcode,
                            promo_price, promo_active, tax_rate, active, image_url, sync_status
                        ) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,'synced')""",
                        [
                            row["id"],
                            row["sku"],
                            plano,
                            row["name"],
                            row.get("description") or "",
                            row.get("price") or 0,
                            row.get("cost") or 0,
                            row.get("category") or "Lainnya",
                            row.get("stock") or 0,
                            row.get("reserved_stock") or 0,
                            row.get("min_stock") or 0,
                            row.get("unit") or "pcs",
                            row.get("barcode") or "",
                            row.get("promo_price") or 0,
                            row.get("promo_active") or 0,
                            row.get("tax_rate") if row.get("tax_rate") is not None else -1,
                            1,
                            img_url,
                        ],
                    )
                )
            results = turso_exec_batch(pipeline_url, token, batch)
            errs = [r["error"] for r in results if "error" in r]
            if errs:
                raise RuntimeError(f"Turso seed batch errors: {errs[:3]}")
            inserted += len(batch)
        turso_exec_batch(pipeline_url, token, [("PRAGMA foreign_keys = ON", [])])
        print(f"[Turso SEED] Inserted {inserted} active products into {raw_url}.")
    else:
        items = list(manifest_by_sku.items())
        chunk_size = 25
        updated = 0
        for i in range(0, len(items), chunk_size):
            batch = []
            for sku, m in items[i : i + chunk_size]:
                batch.append(
                    (
                        "UPDATE products SET planogram=?, image_url=?, sync_status='synced' WHERE sku=?",
                        [m.get("planogram", ""), m.get("image_url", ""), sku],
                    )
                )
            results = turso_exec_batch(pipeline_url, token, batch)
            for r in results:
                if "error" in r:
                    print("  [Turso ERR]", r["error"])
                else:
                    updated += int(r.get("affected_row_count", 0))
        print(f"[Turso PATCH] Updated {updated} rows (prices/cost/stock untouched).")

    # Verification query
    res = turso_exec_batch(
        pipeline_url,
        token,
        [
            (
                "SELECT COUNT(*), SUM(CASE WHEN COALESCE(planogram,'') != '' THEN 1 ELSE 0 END), "
                "SUM(CASE WHEN COALESCE(image_url,'') != '' THEN 1 ELSE 0 END) FROM products WHERE active=1",
                [],
            )
        ],
    )
    rows = res[0].get("rows", []) if res else []
    if rows:
        vals = [c.get("value") for c in rows[0]]
        print(f"[Turso CHECK] active={vals[0]}, with_planogram={vals[1]}, with_image_url={vals[2]}")


def main():
    p = argparse.ArgumentParser()
    p.add_argument("--manifest", default=DEFAULT_MANIFEST)
    p.add_argument("--sqlite", help="Path to local SQLite DB")
    p.add_argument("--turso-config", help="Path to JSON file with turso_url & turso_token")
    p.add_argument("--seed-from-backup", help="DEV ONLY: copy active products from backup DB before applying planogram/images")
    p.add_argument("--allow-prod", action="store_true", help="Explicitly allow modifying a non-dev Turso DB")
    args = p.parse_args()

    if not args.sqlite and not args.turso_config:
        p.error("Provide --sqlite and/or --turso-config")

    with open(args.manifest, "r", encoding="utf-8") as f:
        manifest = json.load(f)
    manifest_by_sku = {m["sku"]: m for m in manifest}

    seed_rows = None
    if args.seed_from_backup:
        if not args.allow_prod and args.turso_config:
            with open(args.turso_config, "r", encoding="utf-8") as f:
                turl = (json.load(f).get("turso_url") or "").lower()
            if "dev" not in turl:
                raise RuntimeError("Refusing --seed-from-backup on non-dev Turso URL!")
        seed_rows = load_backup_products(args.seed_from_backup)
        print(f"[Backup] Loaded {len(seed_rows)} active products from {args.seed_from_backup}")

    if args.sqlite:
        apply_sqlite(args.sqlite, manifest_by_sku, seed_rows)
    if args.turso_config:
        apply_turso(args.turso_config, manifest_by_sku, seed_rows, args.allow_prod)


if __name__ == "__main__":
    main()

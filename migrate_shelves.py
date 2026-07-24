#!/usr/bin/env python3
"""Migration des etageres systeme __xxx__ -> xxx. Execute AVANT redemarrage."""
import json, os, shutil, glob

DATA = r"C:\Users\nicol\Desktop\Projet Parnasse\data\libraries"

RENAME = {
    "__bureau__": "bureau", "__miroir__": "miroir",
    "__blocs_perdus__": "blocs-perdus", "__conversations__": "conversations",
    "__objectif__": "objectif", "__chronologie__": "chronologie",
    "__memoire__": "memoire", "__idees__": "idees",
    "__resultats__": "resultats", "__outils__": "outils",
    "__interaction__": "interaction",
    "__tas__": "tas",
}

count = 0

# Delete stale __idees__/ in Etatli (non-UUID, orphan)
orphan = os.path.join(DATA, "f8416a2f-8c6b-5513-a336-1a2a67de44f3", "etageres", "__idees__")
if os.path.isdir(orphan):
    shutil.rmtree(orphan)
    print(f"SUPPRIME orphelin: __idees__/")

# Process all libraries
for lib_root in glob.glob(os.path.join(DATA, "*")):
    etag_root = os.path.join(lib_root, "etageres")
    if not os.path.isdir(etag_root):
        continue
    lib_id = os.path.basename(lib_root)[:8]

    for et_name in os.listdir(etag_root):
        et_path = os.path.join(etag_root, et_name)
        if not os.path.isdir(et_path):
            continue
        meta = os.path.join(et_path, ".metadata.json")
        if not os.path.isfile(meta):
            continue

        dirty = False
        with open(meta, 'r', encoding='utf-8') as f:
            data = json.load(f)

        title = data.get("title", "")
        if title in RENAME:
            data["title"] = RENAME[title]
            print(f"  [{lib_id}] etagere {title} -> {RENAME[title]}")
            dirty = True
            count += 1

        # Process blocs
        for b_name in os.listdir(et_path):
            b_dir = os.path.join(et_path, b_name)
            b_meta = os.path.join(b_dir, ".metadata.json")
            if not os.path.isdir(b_dir) or not os.path.isfile(b_meta):
                continue

            with open(b_meta, 'r', encoding='utf-8') as f:
                bd = json.load(f)

            bdirty = False
            bt = bd.get("title", "")
            if bt in RENAME:
                bd["title"] = RENAME[bt]
                bdirty = True
                count += 1
            be = bd.get("etagere_id", "")
            if be in RENAME:
                bd["etagere_id"] = RENAME[be]
                bdirty = True
                count += 1
            if bdirty:
                with open(b_meta, 'w', encoding='utf-8') as f:
                    json.dump(bd, f, ensure_ascii=False, indent=2)

        if dirty:
            with open(meta, 'w', encoding='utf-8') as f:
                json.dump(data, f, ensure_ascii=False, indent=2)

print(f"\nTotal: {count} champs mis a jour")

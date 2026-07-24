#!/usr/bin/env python3
"""
Renomme toutes les étagères système : retire les doubles underscores.
__xxx__ → xxx (sauf blocs_perdus → blocs-perdus)
"""

import os
import re
import glob

REPLACEMENTS = [
    # System shelves (system_shelves.go)
    ('"__bureau__"', '"bureau"'),
    ('"__miroir__"', '"miroir"'),
    ('"__blocs_perdus__"', '"blocs-perdus"'),
    ('"__tas__"', '"tas"'),
    # Établi shelves (etabli.go)
    ('"__objectif__"', '"objectif"'),
    ('"__chronologie__"', '"chronologie"'),
    ('"__memoire__"', '"memoire"'),
    ('"__idees__"', '"idees"'),
    ('"__resultats__"', '"resultats"'),
    ('"__outils__"', '"outils"'),
    ('"__interaction__"', '"interaction"'),
    # Conversations
    ('"__conversations__"', '"conversations"'),
]

COEUR_DIR = r"C:\Users\nicol\Desktop\Projet Parnasse\coeur"

def replace_in_file(filepath):
    with open(filepath, 'r', encoding='utf-8') as f:
        content = f.read()
    
    original = content
    for old, new in REPLACEMENTS:
        content = content.replace(old, new)
    
    if content != original:
        with open(filepath, 'w', encoding='utf-8', newline='\r\n') as f:
            f.write(content)
        return True
    return False

# Tous les fichiers .go dans coeur (et sous-dossiers)
go_files = glob.glob(os.path.join(COEUR_DIR, '**', '*.go'), recursive=True)
changed = []
for fp in go_files:
    if replace_in_file(fp):
        changed.append(os.path.relpath(fp, COEUR_DIR))

print(f"Fichiers modifies ({len(changed)}):")
for f in changed:
    print(f"  {f}")

# Vérification : il ne devrait plus rester de "__xxx__" dans le code
remaining = []
for fp in go_files:
    with open(fp, 'r', encoding='utf-8') as f:
        content = f.read()
    # Cherche "__quelquechose__" qui est entre guillemets (string Go)
    matches = re.findall(r'"[_]{2}[a-zA-Z_\-]+[_]{2}"', content)
    for m in matches:
        remaining.append((os.path.relpath(fp, COEUR_DIR), m))

if remaining:
    print(f"\n⚠️  {len(remaining)} occurrences restantes :")
    for f, m in remaining:
        print(f"  {f}: {m}")
else:
    print("\n✅ Aucune occurrence restante dans les strings Go.")

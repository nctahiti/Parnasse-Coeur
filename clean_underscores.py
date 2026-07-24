"""Remove all remaining __xxx__ references from loop.go and parnasse.go."""
import os
import re

files = [
    r"C:\Users\nicol\Desktop\Projet Parnasse\coeur\internal\agent\loop.go",
    r"C:\Users\nicol\Desktop\Projet Parnasse\coeur\internal\agent\tools\parnasse.go",
]

replacements = {
    "__chronologie__": "resultats",
    "__resultats__": "resultats",
    "__memoire__": "memoire",
    "__tas__": "tas",
    "__miroir__": "miroir",
    "__bureau__": "bureau",
    "__objectif__": "objectif",
    "__idees__": "idees",
    "__outils__": "outils",
    "__interaction__": "interaction",
    # Also fix the NOMS SYMBOLIQUES mentions
    "NOMS SYMBOLIQUES": "NOMS D'ETAGERES",
}

for filepath in files:
    with open(filepath, 'r', encoding='utf-8') as f:
        content = f.read()
    
    changes = 0
    for old, new in replacements.items():
        n = content.count(old)
        if n > 0:
            content = content.replace(old, new)
            changes += n
            print(f"  {filepath.split(os.sep)[-1]:15s}  {old:25s} -> {new:25s}  ({n})")
    
    if changes > 0:
        with open(filepath, 'w', encoding='utf-8', newline='\r\n') as f:
            f.write(content)
        print(f"  -> {changes} changes in {filepath.split(os.sep)[-1]}\n")
    else:
        print(f"  No changes in {filepath.split(os.sep)[-1]}\n")



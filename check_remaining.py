import os, re, glob

COEUR_DIR = r"C:\Users\nicol\Desktop\Projet Parnasse\coeur"
go_files = glob.glob(os.path.join(COEUR_DIR, '**', '*.go'), recursive=True)

remaining = []
for fp in go_files:
    with open(fp, 'r', encoding='utf-8') as f:
        content = f.read()
    matches = re.findall(r'"[_]{2}[a-zA-Z_\-]+[_]{2}"', content)
    for m in matches:
        remaining.append((os.path.relpath(fp, COEUR_DIR), m))

if remaining:
    print(f"OCCURRENCES RESTANTES ({len(remaining)}):")
    for f, m in remaining:
        print(f"  {f}: {m}")
else:
    print("OK - aucune occurrence restante")

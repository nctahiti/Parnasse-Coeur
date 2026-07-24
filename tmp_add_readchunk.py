import os, sys

# Force UTF-8 output
sys.stdout.reconfigure(encoding='utf-8')

path = r'C:\Users\nicol\Desktop\Projet Parnasse\coeur\internal\agent\tools\registry.go'

with open(path, 'r', encoding='utf-8') as f:
    content = f.read()

idx = content.find('"list_blocs"')
if idx == -1:
    print("ERROR: list_blocs not found")
    exit(1)

# Find the closing }, after list_blocs
closing = content.find('\t\t},', idx)
if closing == -1:
    print("ERROR: closing not found")
    exit(1)

# Move past the closing }, to end of line
line_end = content.find('\n', closing)
insert_pos = line_end + 1

insert = '''\t\t{
\t\t\tName:        "read_chunk",
\t\t\tFamily:      "read",
\t\t\tDescription: "Lire un chunk precis d'une note par son index (0-based). Utilise context=N pour afficher les N chunks voisins avant/apres. Pratique pour cibler un passage sans tout recharger.",
\t\t\tArgsSchema:  "★ note_id=\\"uuid\\" ○ chunk_index=\\"nombre\\" ○ context=\\"nombre\\"",
\t\t},

'''

content = content[:insert_pos] + '\n' + insert + content[insert_pos:]

with open(path, 'w', encoding='utf-8') as f:
    f.write(content)

print("OK")

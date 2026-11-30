package mwanachamagit

import "strings"

const sqlQueryWalk = `WITH RECURSIVE
head(tree) AS (
  SELECT t.sha FROM main.{commits} c
  JOIN main.{trees} t ON t.id = c.tree_id
  WHERE c.id = (SELECT b.head_commit_id FROM main.{branches} b WHERE b.id = ? AND NOT b.deleted)),
seg(n, name) AS (SELECT j.key + 1, j.value FROM json_each(?) j),
walk(n, tree) AS (
  SELECT 0, tree FROM head
  UNION ALL
  SELECT walk.n + 1, json_extract(e.value, '$.sha')
  FROM walk
  JOIN seg ON seg.n = walk.n + 1
  JOIN main.{trees} t ON t.sha = walk.tree AND NOT t.deleted
  JOIN json_each(t.entries) e ON json_extract(e.value, '$.name') = seg.name AND json_extract(e.value, '$.mode') = '040000'),`

const sqlFolderListing = sqlQueryWalk + `
folder(tree) AS (SELECT tree FROM walk WHERE n = (SELECT count(*) FROM seg))
SELECT json_extract(e.value, '$.name') AS name, json_extract(e.value, '$.mode') AS mode, json_extract(e.value, '$.sha') AS sha
FROM folder
JOIN main.{trees} t ON t.sha = folder.tree AND NOT t.deleted
JOIN json_each(t.entries) e
ORDER BY name;`

const sqlRecursiveListing = sqlQueryWalk + `
under(tree, path) AS (
  SELECT tree, '' FROM walk WHERE n = (SELECT count(*) FROM seg)
  UNION ALL
  SELECT json_extract(e.value, '$.sha'), under.path || json_extract(e.value, '$.name') || '/'
  FROM under
  JOIN main.{trees} t ON t.sha = under.tree AND NOT t.deleted
  JOIN json_each(t.entries) e ON json_extract(e.value, '$.mode') = '040000')
SELECT under.path || json_extract(e.value, '$.name') AS path, json_extract(e.value, '$.mode') AS mode, json_extract(e.value, '$.sha') AS sha
FROM under
JOIN main.{trees} t ON t.sha = under.tree AND NOT t.deleted
JOIN json_each(t.entries) e ON json_extract(e.value, '$.mode') <> '040000'
ORDER BY path;`

func sqlQueryFor(query string, t tableSet) string {
	return strings.NewReplacer(
		"{branches}", t.Branches,
		"{commits}", t.Commits,
		"{trees}", t.Trees,
	).Replace(query)
}

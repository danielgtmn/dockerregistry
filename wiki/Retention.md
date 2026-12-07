# Retention

Rules delete old tags; a cleanup afterwards frees the space of what no tag
needs any more. Both run on a schedule, every night at 3:00 by default.

## Rules

A rule names the repositories it applies to (a pattern), how many of their
newest tags to keep, and tags that always stay. Rules are tried in order;
the first that matches a repository decides. Repositories no rule matches
keep every tag.

```sh
dockerregistry admin retention add -keep-all 'team/important'   # first: leave this one alone
dockerregistry admin retention add -keep 10 -keep-tags 'latest,release-*' 'team/**'
dockerregistry admin retention list
dockerregistry admin retention remove <rule id>
```

"Newest" is when the image was built (from the image itself); tags whose
build time is unknown count as oldest, in alphabetical order. Deleting a
tag never deletes another tag of the same image.

## Patterns

| Pattern | Matches |
|---------|---------|
| `*` | any characters except `/` |
| `**` | anything, including `/` (`team/**` matches `team/app` and `team/a/b`) |
| `?` | one character |
| `[0-9]`, `[!a]` | one of, or none of, the characters |
| `{main,develop}` | one of the alternatives |

## Running

```sh
dockerregistry admin retention run -dry-run   # only lists what would go
dockerregistry admin retention run            # now
dockerregistry admin gc                       # only the cleanup
```

The cleanup removes images no tag (or multi-platform image or signature)
uses, then layers no image uses, and unfinished uploads older than a day.
Anything younger than an hour is left alone, so a push in progress is
safe (`-gc-grace`).

## Without stored rules

For a single rule for everything, settings are enough:

```sh
DOCKERREGISTRY_RETENTION_KEEP=10
DOCKERREGISTRY_RETENTION_KEEP_TAGS=latest,release-*
DOCKERREGISTRY_RETENTION_REPOSITORIES=**
DOCKERREGISTRY_RETENTION_SCHEDULE='0 4 * * *'
DOCKERREGISTRY_RETENTION_TZ=Europe/Berlin
DOCKERREGISTRY_RETENTION_DRY_RUN=true          # only log at first
```

It applies to repositories no stored rule matches. The schedule is a cron
expression (minute, hour, day, month, weekday) or `@daily`, `@hourly`;
`off` turns scheduled runs off.

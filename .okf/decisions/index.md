# Decisions

* [Serve the OCI API directly](oci-api-directly.md) - The registry implements the distribution API itself on depot instead of running distribution/registry with a depot storage driver.
* [Blobs as parts](blobs-as-parts.md) - Every upload chunk is its own object in depot and a blob is the list of its parts in the database, because depot can neither append nor copy nor rename.
* [Sign-in with sesam](sesam-sign-in.md) - Users and passwords live in sesam; access tokens and bearer tokens are the registry's own until sesam has a token plugin.
* [Retention built in](retention-built-in.md) - docker-cleanup's tag selection is ported to Go and runs inside the registry, followed by garbage collection.
* [AGPL-3.0](license.md) - The registry is a product and takes the license of OwnMail and OwnCMS.

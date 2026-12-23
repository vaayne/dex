-- name: GetPluginArtifactOwner :one
SELECT owner FROM plugin_artifact_owners WHERE plugin_name = ?;

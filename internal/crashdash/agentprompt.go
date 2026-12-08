package crashdash

import (
	_ "embed"
	"strconv"
	"strings"
)

//go:embed agent_prompt.txt
var agentPromptTemplate string

// PromptValues fill the agent setup prompt.
type PromptValues struct {
	SiteURL, AppName, PackageName, AppID, IngestKey, UploadToken string
	RetentionDays                                                int
}

// AgentPrompt is the ready-to-paste prompt for an AI coding agent working inside the Android project.
func AgentPrompt(v PromptValues) string {
	return strings.NewReplacer(
		"{{siteUrl}}", v.SiteURL,
		"{{ingestUrl}}", v.SiteURL+"/api/ingest/acra",
		"{{mappingUrl}}", v.SiteURL+"/api/mapping",
		"{{appName}}", v.AppName,
		"{{packageName}}", v.PackageName,
		"{{appId}}", v.AppID,
		"{{ingestKey}}", v.IngestKey,
		"{{uploadToken}}", v.UploadToken,
		"{{retentionDays}}", strconv.Itoa(v.RetentionDays),
	).Replace(agentPromptTemplate)
}

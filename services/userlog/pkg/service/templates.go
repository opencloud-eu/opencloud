package service

import "github.com/opencloud-eu/opencloud/pkg/l10n"

// the available templates
var (
	VirusFound = NotificationTemplate{
		Subject: l10n.Template("Virus found"),
		Message: l10n.Template("Virus found in {resource}. Upload not possible. Virus: {virus}"),
	}

	PoliciesEnforced = NotificationTemplate{
		Subject: l10n.Template("Policies enforced"),
		Message: l10n.Template("The file {resource} was deleted because it violates the restrictions of this cloud. This could be due to an unsupported file type, potentially harmful or prohibited content, or file size limits."),
	}

	SpaceShared = NotificationTemplate{
		Subject: l10n.Template("Space shared"),
		Message: l10n.Template("{user} added you to Space {space}"),
	}

	SpaceUnshared = NotificationTemplate{
		Subject: l10n.Template("Removed from Space"),
		Message: l10n.Template("{user} removed you from Space {space}"),
	}

	SpaceDisabled = NotificationTemplate{
		Subject: l10n.Template("Space disabled"),
		Message: l10n.Template("{user} disabled Space {space}"),
	}

	SpaceDeleted = NotificationTemplate{
		Subject: l10n.Template("Space deleted"),
		Message: l10n.Template("{user} deleted Space {space}"),
	}

	SpaceMembershipExpired = NotificationTemplate{
		Subject: l10n.Template("Membership expired"),
		Message: l10n.Template("Access to Space {space} lost"),
	}

	ShareCreated = NotificationTemplate{
		Subject: l10n.Template("Resource shared"),
		Message: l10n.Template("{user} shared {resource} with you"),
	}

	ShareRemoved = NotificationTemplate{
		Subject: l10n.Template("Resource unshared"),
		Message: l10n.Template("{user} unshared {resource} with you"),
	}

	// ShareCreatedByProvider is used for federated shares when the sharer cannot be resolved.
	ShareCreatedByProvider = NotificationTemplate{
		Subject: l10n.Template("Resource shared"),
		Message: l10n.Template("Someone at {provider} shared {resource} with you"),
	}

	// ShareRemovedByProvider is used for federated unshares when the sharer cannot be resolved.
	ShareRemovedByProvider = NotificationTemplate{
		Subject: l10n.Template("Resource unshared"),
		Message: l10n.Template("Someone at {provider} unshared {resource} with you"),
	}

	// ShareCreatedBySomeone is used for federated shares when neither the sharer nor its
	// provider can be named.
	ShareCreatedBySomeone = NotificationTemplate{
		Subject: l10n.Template("Resource shared"),
		Message: l10n.Template("Someone shared {resource} with you"),
	}

	// ShareRemovedBySomeone is used for federated unshares when neither the sharer nor its
	// provider can be named.
	ShareRemovedBySomeone = NotificationTemplate{
		Subject: l10n.Template("Resource unshared"),
		Message: l10n.Template("Someone unshared {resource} with you"),
	}

	// ShareUpdated is used when the permissions of a federated share change.
	ShareUpdated = NotificationTemplate{
		Subject: l10n.Template("Share permissions changed"),
		Message: l10n.Template("{user} changed your permissions for {resource}"),
	}

	// ShareUpdatedByProvider is used when the sharer cannot be resolved.
	ShareUpdatedByProvider = NotificationTemplate{
		Subject: l10n.Template("Share permissions changed"),
		Message: l10n.Template("Someone at {provider} changed your permissions for {resource}"),
	}

	// ShareUpdatedBySomeone is used when neither the sharer nor its provider can be named.
	ShareUpdatedBySomeone = NotificationTemplate{
		Subject: l10n.Template("Share permissions changed"),
		Message: l10n.Template("Someone changed your permissions for {resource}"),
	}

	// ContactRemovedByProvider is used when a federated user removed the contact. The contact is gone
	// here as well, so only its provider can be named.
	ContactRemovedByProvider = NotificationTemplate{
		Subject: l10n.Template("Contact removed"),
		Message: l10n.Template("Someone at {provider} removed you from their contacts"),
	}

	// ContactRemovedBySomeone is used when the provider can't be named either.
	ContactRemovedBySomeone = NotificationTemplate{
		Subject: l10n.Template("Contact removed"),
		Message: l10n.Template("Someone removed you from their contacts"),
	}

	Mention = NotificationTemplate{
		Subject: l10n.Template("You have been mentioned"),
		Message: l10n.Template("{user} mentioned you in {resource}"),
	}

	ShareExpired = NotificationTemplate{
		Subject: l10n.Template("Share expired"),
		Message: l10n.Template("Access to {resource} expired"),
	}

	PlatformDeprovision = NotificationTemplate{
		Subject: l10n.Template("Instance will be shut down and deprovisioned"),
		Message: l10n.Template("Attention! The instance will be shut down and deprovisioned on {date}. Download all your data before that date as no access past that date is possible."),
	}
)

// holds the information to turn the raw template into a parseable go template
// ocmTemplates are the templates for a federated share, depending on how much we know about the sharer
type ocmTemplates struct {
	user     NotificationTemplate
	provider NotificationTemplate
	unknown  NotificationTemplate
}

var (
	ocmShareCreatedTemplates = ocmTemplates{user: ShareCreated, provider: ShareCreatedByProvider, unknown: ShareCreatedBySomeone}
	ocmShareUpdatedTemplates = ocmTemplates{user: ShareUpdated, provider: ShareUpdatedByProvider, unknown: ShareUpdatedBySomeone}
	ocmShareRemovedTemplates = ocmTemplates{user: ShareRemoved, provider: ShareRemovedByProvider, unknown: ShareRemovedBySomeone}
)

var _placeholders = map[string]string{
	"{user}":     "{{ .username }}",
	"{space}":    "{{ .spacename }}",
	"{resource}": "{{ .resourcename }}",
	"{virus}":    "{{ .virusdescription }}",
	"{date}":     "{{ .date }}",
	"{provider}": "{{ .provider }}",
}

// NotificationTemplate is the data structure for the notifications
type NotificationTemplate struct {
	Subject string
	Message string
}

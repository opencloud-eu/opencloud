// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package upload

// StorageKey is a key of the Storage map of an upload session (tusd.FileInfo.Storage), where the
// storage keeps what it knows about the upload: the target node, its space, the user and the audit
// context. The map is persisted in the session's .info file, so the keys are part of its on-disk
// format: sessions written by one version are read by the next one after an upgrade, so the
// values of these constants must never change.
type StorageKey string

// The keys of the Storage map of an upload session.
const (
	StorageKeyType                StorageKey = "Type"
	StorageKeyNodeName            StorageKey = "NodeName"
	StorageKeyDir                 StorageKey = "Dir"
	StorageKeyChunk               StorageKey = "Chunk"
	StorageKeyUploadLimit         StorageKey = "UploadLimit"
	StorageKeySpaceRoot           StorageKey = "SpaceRoot"
	StorageKeySpaceGID            StorageKey = "SpaceGid"
	StorageKeyNodeID              StorageKey = "NodeId"
	StorageKeyNodeParentID        StorageKey = "NodeParentId"
	StorageKeyNodeExists          StorageKey = "NodeExists"
	StorageKeySpaceOwnerOrManager StorageKey = "SpaceOwnerOrManager"
	StorageKeySpaceOwnerIdp       StorageKey = "SpaceOwnerIdp"
	StorageKeySpaceOwnerType      StorageKey = "SpaceOwnerType"
	StorageKeySpaceOwnerTenantID  StorageKey = "SpaceOwnerTenantId"
	StorageKeyIdp                 StorageKey = "Idp"
	StorageKeyUserID              StorageKey = "UserId"
	StorageKeyUserTenantID        StorageKey = "UserTenantId"
	StorageKeyUserType            StorageKey = "UserType"
	StorageKeyUserName            StorageKey = "UserName"
	StorageKeyUserDisplayName     StorageKey = "UserDisplayName"
	StorageKeyUserOpaque          StorageKey = "UserOpaque"
	StorageKeyUserGroups          StorageKey = "UserGroups"
	StorageKeyAuditRequest        StorageKey = "AuditRequest"
	StorageKeyAuditPublicShareID  StorageKey = "AuditPublicShareID"
)

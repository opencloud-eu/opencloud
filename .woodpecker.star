"""OpenCloud CI definition
"""

# Repository

repo_slug = "${CI_REPO}"
docker_repo_slug = "opencloudeu/opencloud"

# images
ALPINE_GIT = "alpine/git:latest"
APACHE_TIKA = "apache/tika:4.2.1-SNAPSHOT"
AXLLENT_MAILPIT = "axllent/mailpit:v1.32.0"
CEPH_DAEMON = "ceph/daemon:latest"
CHKO_DOCKER_PUSHRM = "chko/docker-pushrm:1"
CODACY_COVERAGE_REPORTER = "codacy/codacy-coverage-reporter:14.1.3"
COLLABORA_CODE = "collabora/code:24.04.5.1.1"

# The tests of reva run with the race detector, which Go doesn't support with the musl
# libc of the Alpine-based OC_CI_GOLANG.
DOCKER_GOLANG = "docker.io/golang:1.27"
OPEN_SEARCH = "opensearchproject/opensearch:2"

# imagor for the thumbnail parity suite, keep equal to imagortest.Variants
IMAGOR = "shumc/imagor:1.9.11"
IMAGOR_MAGICK = "ghcr.io/cshum/imagor-magick:1.9.11"
MINIO_MC = "quay.io/opencloudeu/minio-mc-ci:1.0"
OC_CI_ALPINE = "owncloudci/alpine:latest"
OC_CI_BAZEL_BUILDIFIER = "quay.io/opencloudeu/bazel-buildifier-ci:latest"
OC_CI_CLAMAVD = "quay.io/opencloudeu/clamav-ci:latest"
OC_CI_DRONE_ANSIBLE = "owncloudci/drone-ansible:latest"
OC_CI_GOLANG = "quay.io/opencloudeu/golang-ci:1.27"
OC_CI_NODEJS = "quay.io/opencloudeu/nodejs-ci:24"
OC_CI_NODEJS_ALPINE = "quay.io/opencloudeu/nodejs-alpine-ci:24"
OC_CI_PHP = "quay.io/opencloudeu/php-alpine-ci:%s"
OC_CI_WAIT_FOR = "quay.io/opencloudeu/wait-for-ci:latest"
OC_CS3_API_VALIDATOR = "opencloudeu/cs3api-validator:latest"
OC_CI_WOPI_VALIDATOR = "quay.io/opencloudeu/wopi-validator-ci:latest"
OC_LITMUS = "owncloudci/litmus:latest"
ONLYOFFICE_DOCUMENT_SERVER = "onlyoffice/documentserver:7.5.1"
PLUGINS_DOCKER_BUILDX = "woodpeckerci/plugin-docker-buildx:latest"
PLUGINS_NOTATION = "registry.heinlein.group/opencloud/notation-wp-plugin:latest"
PLUGINS_GITHUB_RELEASE = "woodpeckerci/plugin-release"
PLUGINS_GIT_ACTION = "quay.io/thegeeklab/wp-git-action"
PLUGINS_S3 = "plugins/s3:1"
PLUGINS_S3_CACHE = "plugins/s3-cache:1"
PLUGINS_SLACK = "plugins/slack:1"
REDIS = "redis:6-alpine"
READY_RELEASE_GO = "woodpeckerci/plugin-ready-release-go:latest"
OPENLDAP = "bitnamilegacy/openldap:2.6"
DEFAULT_PHP_VERSION = "8.4"
CACHE_S3_SERVER = "https://s3.ci.opencloud.eu"
CACHE_S3_CONSOLE = "https://console.s3.ci.opencloud.eu"

# Settings that depend on the visibility of the repository, see profile
PROFILES = {
    "public": {
        # docker and binary releases, release PRs (ready-release-go), license tarball of a release
        "releases": True,
        # PRs to the docs repository, server-testing-docs on GitHub Pages
        "docs": True,
        # nightly tests, translation-sync, purge-cache
        "crons": True,
        # coverage on the public Codacy project
        "codacy": True,
        # the result of a pipeline in the Matrix notification channel
        "notifications": True,
        # the bucket for pipeline info and playwright reports
        "artifactsBucket": "public",
        # a token for the API of Woodpecker
        "woodpeckerToken": "no-auth-needed-on-this-repo",
    },
    "private": {
        "releases": False,
        "docs": False,
        "crons": False,
        "codacy": False,
        "notifications": False,
        "artifactsBucket": {
            "from_secret": "cache_s3_bucket",
        },
        "woodpeckerToken": {
            "from_secret": "openclouders_woodpecker_token",
        },
        # the daily image for private
        "privateDailyImage": {
            # privateDailyImage adds the tag: registry.example.com/project/opencloud:daily
            "repo": {
                "from_secret": "harbor_opencloudintern_repo",
            },
            "logins": [
                {
                    "registry": "https://registry.heinlein.group",
                    "username": {
                        "from_secret": "harbor_opencloudintern_user",
                    },
                    "password": {
                        "from_secret": "harbor_opencloudintern_password",
                    },
                },
            ],
        },
    },
}

def profile(ctx):
    """profile returns the PROFILES entry of the repository

    Args:
      ctx: woodpecker context

    Returns:
      the profile
    """
    if getattr(ctx.repo, "private", True):
        return PROFILES["private"]
    return PROFILES["public"]

dirs = {
    "base": "/woodpecker/src/github.com/%s" % repo_slug,
    "web": "/woodpecker/src/github.com/%s/webTestRunner" % repo_slug,
    "zip": "/woodpecker/src/github.com/%s/zip" % repo_slug,
    "webZip": "/woodpecker/src/github.com/%s/zip/web.tar.gz" % repo_slug,
    "webPnpmZip": "/woodpecker/src/github.com/%s/zip/web-pnpm.tar.gz" % repo_slug,
    "chromiumArchive": "/woodpecker/src/github.com/%s/zip/chromium.tar.gz" % repo_slug,
    "baseGo": "/go/src/github.com/%s" % repo_slug,
    "gobinTar": "go-bin.tar.gz",
    "gobinTarPath": "/go/src/github.com/%s/go-bin.tar.gz" % repo_slug,
    "opencloudConfig": "tests/config/woodpecker/opencloud-config.json",
    "opencloudRevaDataRoot": "/woodpecker/src/github.com/%s/srv/app/tmp/ocis/owncloud/data" % repo_slug,
    "multiServiceOcBaseDataPath": "/woodpecker/src/github.com/%s/multiServiceData" % repo_slug,
    "ocWrapper": "/woodpecker/src/github.com/%s/tests/ocwrapper" % repo_slug,
    "bannedPasswordList": "tests/config/woodpecker/banned-password-list.txt",
    "ocmProviders": "tests/config/woodpecker/providers.json",
    "opencloudBinPath": "opencloud/bin",
    "opencloudBin": "opencloud/bin/opencloud",
    "opencloudBinArtifact": "opencloud-binary-amd64",
    "phpDepsTar": "php-deps.tar.gz",
}

# the PHP dependencies of the acceptance tests, see cachePhpDeps
PHP_DEPS_LOCK_FILES = ["composer.lock", "vendor-bin/behat/composer.lock"]
PHP_DEPS_DIRS = ["vendor-php", "vendor-bin/behat/vendor"]

# OpenCloud URLs
OC_SERVER_NAME = "opencloud-server"

# the regular user that runs the opencloud server in the test pipelines and its home
# directory, see opencloudServer()
OC_SERVER_USER = "tester"
OC_SERVER_HOME = "/home/%s" % OC_SERVER_USER
OC_URL = "https://%s:9200" % OC_SERVER_NAME
OC_DOMAIN = "%s:9200" % OC_SERVER_NAME
FED_OC_SERVER_NAME = "federation-opencloud-server"
OC_FED_URL = "https://%s:10200" % FED_OC_SERVER_NAME
OC_FED_DOMAIN = "%s:10200" % FED_OC_SERVER_NAME
MACHINE_AUTH_API_KEY = "fjsdlfgkjsdlktgersoiulersiltjlekir5[345;lesirtuwe542345wert"

event = {
    "base": {
        "event": ["push", "manual"],
        "branch": "main",
    },
    "cron": {
        "event": "cron",
        "branch": "main",
        "cron": "nightly*",
    },
    "translation_sync": {
        "event": "cron",
        "cron": "translation-sync",
    },
    "purge_cache": {
        "event": "cron",
        "cron": "purge-cache",
    },
    "pull_request": {
        "event": "pull_request",
    },
    "tag": {
        "event": "tag",
    },
}

# The storages the tests run on, see testStorages and testOptions:
#   - pull request: DEFAULT_STORAGE without options ("plain")
#   - [decomposed], [decomposeds3] in the title: these storages with their options
#   - nightly run: all storages with their options, minus what the pull requests run
#   - [full-ci] in the title: both, but no NIGHTLY_ONLY_OPTIONS
#
#   label: prefix of the pipeline names
#   apiOptions, e2eOptions: options (API_TEST_OPTIONS) of the API and the e2e tests,
#                           e2e only "watchfs", no e2e tests for []
#   allSuites: whether the storageIndependent suites run on the storage too
STORAGES = {
    "posix": {
        "label": "posix",
        "apiOptions": ["watchfs", "remotephp"],
        "e2eOptions": ["watchfs"],
        "allSuites": True,
    },
    "decomposed": {
        "label": "decomp",
        "apiOptions": ["plain"],
        "e2eOptions": [],
        "allSuites": False,
    },
    # decomposed with the blobs in S3 (cephService)
    "decomposeds3": {
        "label": "s3",
        "apiOptions": ["plain"],
        "e2eOptions": [],
        "allSuites": False,
    },
}
DEFAULT_STORAGE = "posix"

# watchfs: posix watches the file system, remotephp: WebDAV URLs with remote.php
API_TEST_OPTIONS = {
    "plain": {
        "withRemotePhp": False,
        "enableWatchFs": False,
    },
    "watchfs": {
        "withRemotePhp": False,
        "enableWatchFs": True,
    },
    "remotephp": {
        "withRemotePhp": True,
        "enableWatchFs": False,
    },
}

# only in the nightly run: watchfs has many known failures, and remotephp would make [full-ci]
# so big that GitHub drops some of the commit statuses of its workflows
NIGHTLY_ONLY_OPTIONS = ["watchfs", "remotephp"]

# configuration
config = {
    "cs3ApiTests": {
        "skip": False,
    },
    "wopiValidatorTests": {
        "skip": False,
    },
    "localApiTests": {
        "basic1": {
            "suites": [
                "apiDownloads",
                "apiDepthInfinity",
                "apiLocks",
                "apiActivities",
            ],
            "skip": False,
        },
        "basic2": {
            "suites": [
                "apiArchiver",
                "apiContract",
                "apiCors",
                "apiAsyncUpload",
            ],
            "skip": False,
        },
        "settings": {
            "storageIndependent": True,
            "suites": [
                "apiSettings",
            ],
            "skip": False,
            "withRemotePhp": False,
            "enableWatchFs": False,
            "emailNeeded": True,
            "extraTestEnvironment": {
                "EMAIL_HOST": "email",
                "EMAIL_PORT": "8025",
            },
            "extraServerEnvironment": {
                "OC_ADD_RUN_SERVICES": "notifications",
                "NOTIFICATIONS_SMTP_HOST": "email",
                "NOTIFICATIONS_SMTP_PORT": "1025",
                "NOTIFICATIONS_SMTP_INSECURE": True,
                "NOTIFICATIONS_SMTP_SENDER": "ownCloud <noreply@example.com>",
                "NOTIFICATIONS_DEBUG_ADDR": "0.0.0.0:9174",
            },
        },
        "graph": {
            "storageIndependent": True,
            "suites": [
                "apiGraph",
                "apiServiceAvailability",
                # skip tests for collaborativePosix. see https://github.com/opencloud-eu/opencloud/issues/2036
                #"collaborativePosix",
            ],
            "skip": False,
            "withRemotePhp": False,
        },
        "graphUserGroup": {
            "storageIndependent": True,
            "suites": [
                "apiGraphUserGroup",
            ],
            "skip": False,
            "withRemotePhp": False,
        },
        "spaces": {
            "suites": [
                "apiSpaces",
            ],
            "skip": False,
        },
        "spacesShares": {
            "suites": [
                "apiSpacesShares",
            ],
            "skip": False,
        },
        "spacesDav": {
            "suites": [
                "apiSpacesDavOperation",
            ],
            "skip": False,
        },
        "openExtensions": {
            "suites": [
                "apiOpenExtensions",
            ],
            "skip": False,
        },
        "search1": {
            "storageIndependent": True,
            "suites": [
                "apiSearch1",
            ],
            "skip": False,
            "openSearch": True,
        },
        "search2": {
            "storageIndependent": True,
            "suites": [
                "apiSearch2",
            ],
            "skip": False,
            "openSearch": True,
        },
        "sharingNg": {
            "storageIndependent": True,
            # mostly Graph API, remote.php only changes the WebDAV URLs
            "withRemotePhp": False,
            "suites": [
                "apiReshare",
                "apiSharingNg1",
                "apiSharingNg2",
            ],
            "skip": False,
        },
        "shareInvite": {
            "storageIndependent": True,
            # mostly Graph API, remote.php only changes the WebDAV URLs
            "withRemotePhp": False,
            "suites": [
                "apiSharingNgShareInvitation",
            ],
            "skip": False,
        },
        "linkShare": {
            # mostly Graph API, remote.php only changes the WebDAV URLs
            "withRemotePhp": False,
            "suites": [
                "apiSharingNgLinkSharePermission",
                "apiSharingNgLinkShareRoot",
            ],
            "skip": False,
        },
        "shareRole": {
            "storageIndependent": True,
            # mostly Graph API, remote.php only changes the WebDAV URLs
            "withRemotePhp": False,
            "suites": [
                "apiSharingNgAdditionalShareRole",
            ],
            "skip": False,
        },
        "notification": {
            "storageIndependent": True,
            "suites": [
                "apiNotification",
                "apiGuestLink",
            ],
            "skip": False,
            "withRemotePhp": False,
            "emailNeeded": True,
            "extraTestEnvironment": {
                "EMAIL_HOST": "email",
                "EMAIL_PORT": "8025",
            },
            "extraServerEnvironment": {
                "OC_ADD_RUN_SERVICES": "notifications",
                "NOTIFICATIONS_SMTP_HOST": "email",
                "NOTIFICATIONS_SMTP_PORT": "1025",
                "NOTIFICATIONS_SMTP_INSECURE": True,
                "NOTIFICATIONS_SMTP_SENDER": "ownCloud <noreply@example.com>",
                "NOTIFICATIONS_DEBUG_ADDR": "0.0.0.0:9174",
                "OC_ENABLE_GUEST_LINKS": True,
            },
        },
        "antivirus": {
            "suites": [
                "apiAntivirus",
            ],
            "skip": False,
            "antivirusNeeded": True,
            "extraServerEnvironment": {
                "ANTIVIRUS_SCANNER_TYPE": "clamav",
                "ANTIVIRUS_CLAMAV_SOCKET": "tcp://clamav:3310",
                "POSTPROCESSING_STEPS": "virusscan",
                "OC_ASYNC_UPLOADS": True,
                "OC_ADD_RUN_SERVICES": "antivirus",
                "ANTIVIRUS_DEBUG_ADDR": "0.0.0.0:9297",
            },
        },
        "audit": {
            "storageIndependent": True,
            "suites": [
                "apiAudit",
            ],
            "skip": False,
            "extraServerEnvironment": {
                "OC_AUDIT_ENABLED": True,
                "OC_ADD_RUN_SERVICES": "audit",
            },
        },
        "searchContent": {
            "suites": [
                "apiSearchContent",
            ],
            "skip": False,
            "tikaNeeded": True,
            "openSearch": True,
        },
        "ocm": {
            "suites": [
                "apiOcm",
            ],
            "skip": False,
            "withRemotePhp": False,
            "federationServer": True,
            "emailNeeded": True,
            "extraTestEnvironment": {
                "EMAIL_HOST": "email",
                "EMAIL_PORT": "8025",
            },
            "extraServerEnvironment": {
                "OC_ADD_RUN_SERVICES": "ocm,notifications",
                "OC_ENABLE_OCM": True,
                "OCM_OCM_INVITE_MANAGER_INSECURE": True,
                "OCM_OCM_SHARE_PROVIDER_INSECURE": True,
                "OCM_OCM_STORAGE_PROVIDER_INSECURE": True,
                "OCM_OCM_PROVIDER_AUTHORIZER_PROVIDERS_FILE": "%s" % dirs["ocmProviders"],
                # mail notifications
                "NOTIFICATIONS_SMTP_HOST": "email",
                "NOTIFICATIONS_SMTP_PORT": "1025",
                "NOTIFICATIONS_SMTP_INSECURE": True,
                "NOTIFICATIONS_SMTP_SENDER": "ownCloud <noreply@example.com>",
            },
        },
        "wopi": {
            "storageIndependent": True,
            # mostly the collaboration service, remote.php only changes the WebDAV URLs
            "withRemotePhp": False,
            "suites": [
                "apiCollaboration",
            ],
            "skip": False,
            "collaborationServiceNeeded": True,
            "extraServerEnvironment": {
                "GATEWAY_GRPC_ADDR": "0.0.0.0:9142",
            },
        },
        "authApp": {
            "storageIndependent": True,
            "suites": [
                "apiAuthApp",
            ],
            "skip": False,
            "withRemotePhp": False,
            "enableWatchFs": False,
        },
        "cli": {
            # the posix scan and consistency scenarios need it off
            "enableWatchFs": False,
            "suites": [
                "cliCommands",
            ],
            "skip": False,
            "withRemotePhp": False,
            "antivirusNeeded": True,
            "extraServerEnvironment": {
                "ANTIVIRUS_SCANNER_TYPE": "clamav",
                "ANTIVIRUS_CLAMAV_SOCKET": "tcp://clamav:3310",
                "OC_ASYNC_UPLOADS": True,
                "OC_ADD_RUN_SERVICES": "antivirus",
                "OC_SERVICE_ACCOUNT_ID": "service-account-id",
                "OC_SERVICE_ACCOUNT_SECRET": "service-account-secret",
            },
        },
        "multiTenancy": {
            "storageIndependent": True,
            "suites": [
                "apiTenancy",
            ],
            "skip": False,
            "withRemotePhp": False,
            "ldapNeeded": True,
            "extraTestEnvironment": {
                "USE_PREPARED_LDAP_USERS": True,
            },
            "extraServerEnvironment": {
                "OC_MULTI_TENANT_ENABLED": True,
                "OC_LDAP_USER_SCHEMA_TENANT_ID": "departmentNumber",
                "OC_LDAP_URI": "ldaps://ldap-server:1636",
                "OC_LDAP_INSECURE": True,
                "OC_LDAP_BIND_DN": "cn=admin,dc=opencloud,dc=eu",
                "OC_LDAP_BIND_PASSWORD": "admin",
                "OC_LDAP_GROUP_BASE_DN": "ou=groups,dc=opencloud,dc=eu",
                "OC_LDAP_GROUP_SCHEMA_ID": "entryUUID",
                "OC_LDAP_USER_BASE_DN": "ou=users,dc=opencloud,dc=eu",
                "OC_LDAP_USER_FILTER": "(objectclass=inetOrgPerson)",
                "OC_LDAP_USER_SCHEMA_ID": "entryUUID",
                "OC_LDAP_DISABLE_USER_MECHANISM": "none",
                "GRAPH_IDENTITY_BACKEND": "cs3",
                "GRAPH_LDAP_SERVER_UUID": True,
                "GRAPH_LDAP_GROUP_CREATE_BASE_DN": "ou=custom,ou=groups,dc=opencloud,dc=eu",
                "GRAPH_LDAP_REFINT_ENABLED": True,
                "GROUPS_DRIVER": "null",
                "FRONTEND_READONLY_USER_ATTRIBUTES": "user.onPremisesSamAccountName,user.displayName,user.mail,user.passwordProfile,user.accountEnabled,user.appRoleAssignments",
                "OC_LDAP_SERVER_WRITE_ENABLED": False,
                "OC_EXCLUDE_RUN_SERVICES": "idm",
                "OC_LDAP_USER_ENABLED_ATTRIBUTE": "",
            },
        },
    },
    "coreApiTests": {
        "numberOfParts": 8,
        "skip": False,
        "skipExceptParts": [],
    },
    "e2eTests": {
        "1": {
            "skip": False,
            "suites": [
                "journeys/",
                "smoke/",
            ],
        },
        "2": {
            "skip": False,
            "suites": [
                "admin-settings/",
                "spaces/",
                "rclone-crypt/",
            ],
        },
        "3": {
            "skip": False,
            "suites": [
                "shares/",
                "search/",
            ],
            "tikaNeeded": True,
        },
        "4": {
            "skip": False,
            "suites": [
                "user-settings/",
                "fileaction/",
                "embed",
            ],
        },
        # Runs the search-related e2e-tests against an OpenSearch search-engine.
        "search": {
            "skip": False,
            "suites": [
                "search/",
                "file-action/favorites.feature",
            ],
            "tikaNeeded": True,
            "openSearch": True,
        },
    },
    "e2eMultiService": {
        "testSuites": {
            "skip": False,
            "suites": [
                "smoke/",
                "shares/",
                "search/",
                "journeys/",
                "file-action/",
                "spaces/",
            ],
            "tikaNeeded": True,
        },
    },
    "rocketchat": {
        "channel": "builds",
        "channel_cron": "builds",
        "from_secret": "rocketchat_talk_webhook",
    },
    "binaryReleases": {
        "os": ["linux", "darwin"],
    },
    "dockerReleases": {
        "architectures": ["arm64", "amd64"],
        "production": {
            # NOTE: need to be updated if new production releases are determined
            "tags": ["2.0", "4.0"],
            # NOTE: need to be set to true if patch releases are made from stable-X-branches
            "skip_rolling": "false",
            "repo": docker_repo_slug,
            "build_type": "production",
        },
        "rolling": {
            "repo": docker_repo_slug + "-rolling",
            "build_type": "rolling",
        },
        "daily": {
            "repo": docker_repo_slug + "-rolling",
            "build_type": "daily",
        },
    },
    "litmus": True,
    "codestyle": True,
}

GRAPH_AVAILABLE_ROLES = "b1e2218d-eef8-4d4c-b82d-0f1a1b48f3b5,a8d5fe5e-96e3-418d-825b-534dbdf22b99,fb6c3e19-e378-47e5-b277-9732f9de6e21,58c63c02-1d89-4572-916a-870abc5a1b7d,2d00ce52-1fc2-4dbc-8b95-a73b73395f5a,1c996275-f1c9-4e71-abdf-a42f6495e960,312c0871-5ef7-4b3a-85b6-0e4074c64049,aa97fe03-7980-45ac-9e50-b325749fd7e6,63e64e19-8d43-42ec-a738-2b6af2610efa"

# workspace for pipeline to cache Go dependencies between steps of a pipeline
# to be used in combination with stepVolumeGo
workspace = \
    {
        "base": "/go",
        "path": "src/github.com/%s/" % repo_slug,
    }

# minio mc environment variables
MINIO_MC_ENV = {
    "CACHE_BUCKET": {
        "from_secret": "cache_s3_bucket",
    },
    "MC_HOST": CACHE_S3_SERVER,
    "AWS_ACCESS_KEY_ID": {
        "from_secret": "cache_s3_access_key",
    },
    "AWS_SECRET_ACCESS_KEY": {
        "from_secret": "cache_s3_secret_key",
    },
}

CODACY_ENV = {
    "CODACY_API_TOKEN": {
        "from_secret": "codacy_api_token",
    },
    "CODACY_ORGANIZATION_PROVIDER": "gh",
    "CODACY_USERNAME": "opencloud-eu",
    "CODACY_PROJECT_NAME": "opencloud",
}

def artifactsEnv(ctx):
    """artifactsEnv returns MINIO_MC_ENV with the bucket for pipeline info and playwright reports

    Args:
      ctx: woodpecker context

    Returns:
      the environment
    """
    return dict(MINIO_MC_ENV, ARTIFACTS_BUCKET = profile(ctx)["artifactsBucket"])

CI_HTTP_PROXY_ENV = {
    "HTTP_PROXY": {
        "from_secret": "ci_http_proxy",
    },
    "HTTPS_PROXY": {
        "from_secret": "ci_http_proxy",
    },
}

def prefixStepCommands(pipeline, commands = [], skip_steps = []):
    default_skip_steps = ["fetch-previous-run", "evaluate-previous-run"]
    skip_steps = default_skip_steps + skip_steps
    for step in pipeline["steps"]:
        if "commands" in step.keys() and step["name"] not in skip_steps:
            step["commands"] = commands + step["commands"]

def pipelineDependsOn(pipeline, dependant_pipelines, optional = False):
    if type(pipeline) == "list":
        pipeline = pipeline[0]
    depends = getPipelineNames(dependant_pipelines, optional = optional)
    if "depends_on" in pipeline.keys():
        pipeline["depends_on"] = pipeline["depends_on"] + depends
    else:
        pipeline["depends_on"] = depends
    return pipeline

def getPipelineNames(pipelines = [], optional = False):
    names = []
    for pipeline in pipelines:
        if optional:
            names.append({"name": pipeline["name"], "optional": True})
        else:
            names.append(pipeline["name"])
    return names

def main(ctx):
    """main is the entrypoint for woodpecker

    Args:
      ctx: woodpecker passes a context with information which the pipeline can be adapted to

    Returns:
      none
    """

    settings = profile(ctx)

    if ctx.build.event == "cron" and not settings["crons"]:
        return []

    if ctx.build.event == "cron" and ctx.build.cron == "translation-sync":
        return translation_sync(ctx)

    if ctx.build.event == "cron" and ctx.build.cron == "purge-cache":
        return [purgeS3Cache()]

    is_release_pr = (ctx.build.event == "pull_request" and "🎉 release" in ctx.build.title.lower())
    if is_release_pr:
        return checkVersionPlaceholder() + \
               licenseCheck(ctx) + \
               notifyMatrixCheckSteps(ctx, getPipelineNames(licenseCheck(ctx) + checkVersionPlaceholder()))

    build_release_helpers = readyReleaseGo() if settings["releases"] else []

    build_release_helpers.append(
        pipelineDependsOn(
            licenseCheck(ctx),
            getGoBinForTesting(ctx),
        ),
    )

    test_pipelines = \
        codestyle(ctx) + \
        checkGherkinLint(ctx) + \
        checkTestSuitesInExpectedFailures(ctx) + \
        buildWebCache(ctx) + \
        cacheBrowsers(ctx) + \
        getGoBinForTesting(ctx) + \
        cachePhpDeps(ctx) + \
        buildOpencloudBinaryForTesting(ctx) + \
        checkStarlark(ctx) + \
        build_release_helpers + \
        testOpencloudAndUploadResults(ctx) + \
        lintReva(ctx) + \
        revaTestPipelines(ctx) + \
        codacyCoverage(ctx) + \
        testPipelines(ctx)

    pipelines = test_pipelines

    if settings["releases"]:
        pipelines += dockerReleases(ctx) + binaryReleases(ctx)

    if settings.get("privateDailyImage"):
        pipelines += privateDailyImage(ctx)

    if settings["docs"]:
        pipelines += genDocsPr(ctx) + serverTestingDocs(ctx)

    pipelines += notifyMatrixCheckSteps(ctx, getPipelineNames(testPipelines(ctx) + revaTestPipelines(ctx), optional = True))

    pipelineSanityChecks(pipelines)
    return pipelines

def savePipelineInfoStep(ctx):
    settings = profile(ctx)
    return [
        {
            "name": "save-pipeline-info",
            "image": MINIO_MC,
            "environment": dict(
                artifactsEnv(ctx),
                CI_WOODPECKER_TOKEN = settings["woodpeckerToken"],
            ),
            "commands": [
                "bash -x tests/config/woodpecker/upload_pipeline_info.sh",
            ],
        },
    ]

def evaluateWorkflowStep(ctx):
    # the pipeline info that savePipelineInfoStep uploaded for the previous run of this commit;
    # with mc, because the bucket of a private repository can't be read anonymously
    return [
        {
            "name": "fetch-previous-run",
            "image": MINIO_MC,
            "environment": artifactsEnv(ctx),
            "commands": [
                "mc alias set s3 $MC_HOST $AWS_ACCESS_KEY_ID $AWS_SECRET_ACCESS_KEY",
                "mc cp s3/$ARTIFACTS_BUCKET/$CI_REPO_NAME/pipelines/$CI_COMMIT_SHA-$CI_PIPELINE_EVENT/pipeline_info.json previous_pipeline_info.json || true",
            ],
            # without the pipeline info, all workflows run
            "failure": "ignore",
        },
        {
            "name": "evaluate-previous-run",
            "image": OC_CI_NODEJS_ALPINE,
            "commands": [
                "node tests/config/woodpecker/evaluate_pipeline.js",
            ],
        },
    ]

def cachePipeline(ctx, name, steps):
    pipeline = {
        "name": "cache-%s" % name,
        "steps": steps,
        "when": [
            {
                "event": ["push", "manual"],
                "branch": ["main", "stable-*"],
            },
            event["cron"],
            {
                "event": "pull_request",
                "path": {
                    "exclude": skipIfUnchanged(ctx, "base"),
                },
            },
        ],
    }
    return pipeline

def buildWebCache(ctx):
    return [
        cachePipeline(ctx, "web", generateWebCache(ctx)),
        cachePipeline(ctx, "web-pnpm", generateWebPnpmCache(ctx)),
    ]

def testOpencloudAndUploadResults(ctx):
    unit_pipeline = testOpencloud(ctx)

    ######################################################################
    # The triggers have been disabled for now, since the govulncheck can #
    # not silence single, acceptable vulnerabilities.                    #
    # See https://github.com/owncloud/ocis/issues/9527 for more details. #
    # FIXME: RE-ENABLE THIS ASAP!!!                                      #
    ######################################################################

    #security_scan = scanOpencloud(ctx)
    #return [security_scan] + unit_pipeline + [scan_result_upload]
    return unit_pipeline

def testPipelines(ctx):
    pipelines = []

    # these tests have no options
    for storage in [storage for storage in testStorages(ctx) if "plain" in testOptions(ctx, storage, "api")]:
        if config["litmus"]:
            pipelines += litmus(ctx, storage)
        if "skip" not in config["cs3ApiTests"] or not config["cs3ApiTests"]["skip"]:
            pipelines += cs3ApiTests(ctx, storage)
        if "skip" not in config["wopiValidatorTests"] or not config["wopiValidatorTests"]["skip"]:
            pipelines += wopiValidatorTests(ctx, storage, "builtin")
            pipelines += wopiValidatorTests(ctx, storage, "cs3")

    pipelines += localApiTestPipeline(ctx)
    pipelines += coreApiTestPipeline(ctx)
    pipelines += e2eTestPipeline(ctx)
    pipelines += multiServiceE2ePipeline(ctx)

    return sorted(pipelines, key = storageOrder)

def getGoBinForTesting(ctx):
    pipeline = {
        "name": "get-go-bin-cache",
        "steps": checkGoBinCache() +
                 cacheGoBin(),
        "when": [
            event["tag"],
            event["cron"],
            {
                "event": ["push", "manual"],
                "branch": ["main", "stable-*"],
            },
            {
                "event": "pull_request",
                "path": {
                    "exclude": skipIfUnchanged(ctx, "unit-tests"),
                },
            },
        ],
        "workspace": workspace,
    }
    return [pipeline]

def unitTestTrigger(ctx):
    """unitTestTrigger returns the "when" of the pipelines that lint and unit test the Go code

    The pipeline that sends the final coverage report depends on the test pipelines, and
    Woodpecker drops a pipeline whose dependency was filtered out, so they all must run
    under the same conditions.

    Args:
      ctx: woodpecker context

    Returns:
      the "when" list
    """
    return [
        event["base"],
        event["cron"],
        {
            "event": "pull_request",
            "path": {
                "exclude": skipIfUnchanged(ctx, "unit-tests"),
            },
        },
    ]

def checkGoBinCache():
    return [{
        "name": "check-go-bin-cache",
        "image": MINIO_MC,
        "environment": MINIO_MC_ENV,
        "commands": [
            "bash -x %s/tests/config/woodpecker/check_go_bin_cache.sh %s %s" % (dirs["baseGo"], dirs["baseGo"], dirs["gobinTar"]),
        ],
    }]

def cacheGoBin():
    return [
        {
            "name": "bingo-get",
            "image": OC_CI_GOLANG,
            "commands": [
                ". ./.env",
                "if $BIN_CACHE_FOUND; then exit 0; fi",
                "make bingo-update",
            ],
            "environment": CI_HTTP_PROXY_ENV,
        },
        {
            "name": "archive-go-bin",
            "image": OC_CI_NODEJS,
            "commands": [
                ". ./.env",
                "if $BIN_CACHE_FOUND; then exit 0; fi",
                "tar -czf %s /go/bin" % dirs["gobinTarPath"],
            ],
        },
        {
            "name": "cache-go-bin",
            "image": MINIO_MC,
            "environment": MINIO_MC_ENV,
            "commands": [
                ". ./.env",
                "if $BIN_CACHE_FOUND; then exit 0; fi",
                # .bingo folder will change after 'bingo-get'
                # so get the stored hash of a .bingo folder
                "BINGO_HASH=$(cat %s/.bingo_hash)" % dirs["baseGo"],
                # cache using the minio client to the public bucket (long term bucket)
                "mc alias set s3 $MC_HOST $AWS_ACCESS_KEY_ID $AWS_SECRET_ACCESS_KEY",
                "mc cp -r %s s3/$CACHE_BUCKET/opencloud/go-bin/$BINGO_HASH" % (dirs["gobinTarPath"]),
            ],
        },
    ]

def restoreGoBinCache():
    return [
        {
            "name": "restore-go-bin-cache",
            "image": MINIO_MC,
            "environment": MINIO_MC_ENV,
            "commands": [
                # Match check_go_bin_cache.sh so a Go upgrade rebuilds the tools.
                "BINGO_HASH=$({ grep '^go ' %s/go.mod; cat %s/.bingo/*; } | sha256sum | cut -d ' ' -f 1)" % (dirs["baseGo"], dirs["baseGo"]),
                "mc alias set s3 $MC_HOST $AWS_ACCESS_KEY_ID $AWS_SECRET_ACCESS_KEY",
                "mc cp -r -a s3/$CACHE_BUCKET/opencloud/go-bin/$BINGO_HASH/%s %s" % (dirs["gobinTar"], dirs["baseGo"]),
            ],
        },
        {
            "name": "extract-go-bin-cache",
            "image": OC_CI_NODEJS,
            "commands": [
                "tar -xvmf %s -C /" % dirs["gobinTarPath"],
            ],
        },
    ]

def apiTestTrigger(ctx):
    """apiTestTrigger returns the "when" of the API test pipelines and of cachePhpDeps

    The API test pipelines depend on cachePhpDeps, and Woodpecker drops a pipeline whose
    dependency was filtered out, so both must run under the same conditions.

    Args:
      ctx: woodpecker context

    Returns:
      the "when" list
    """
    return [
        event["base"],
        event["cron"],
        {
            "event": "pull_request",
            "path": {
                "exclude": skipIfUnchanged(ctx, "acceptance-tests"),
            },
        },
    ]

def phpDepsHashCommand():
    # the lock files pin every package; the PHP version of the image is part of the key too
    return "PHP_DEPS_HASH=$(cat %s | sha256sum | cut -d ' ' -f 1)-php%s" % (" ".join(PHP_DEPS_LOCK_FILES), DEFAULT_PHP_VERSION)

def cachePhpDeps(ctx):
    """cachePhpDeps installs the PHP dependencies of the acceptance tests once and caches them in S3

    The API test workflows restore them from there instead of each downloading them from GitHub,
    which answers that many downloads with HTTP 429 now and then.
    Every step may fail: the test workflows then install the dependencies themselves, as before.

    Args:
      ctx: woodpecker context

    Returns:
      the pipeline
    """
    cache_path = "s3/$CACHE_BUCKET/opencloud/php-deps/$PHP_DEPS_HASH"
    return [{
        "name": "cache-php-deps",
        "steps": [
            {
                "name": "check-php-deps-cache",
                "image": MINIO_MC,
                "environment": MINIO_MC_ENV,
                "commands": [
                    phpDepsHashCommand(),
                    "mc alias set s3 $MC_HOST $AWS_ACCESS_KEY_ID $AWS_SECRET_ACCESS_KEY",
                    "if mc stat %s/%s; then echo PHP_DEPS_CACHE_FOUND=true >> .env; else echo PHP_DEPS_CACHE_FOUND=false >> .env; fi" % (cache_path, dirs["phpDepsTar"]),
                ],
                "failure": "ignore",
            },
            {
                "name": "install-php-deps",
                "image": OC_CI_PHP % DEFAULT_PHP_VERSION,
                "commands": [
                    ". ./.env",
                    "if $PHP_DEPS_CACHE_FOUND; then exit 0; fi",
                    # if composer is slow (e.g. throttled by GitHub), give up: the test workflows wait for this pipeline
                    "timeout 300 make vendor-bin/behat/vendor",
                    "tar -czf %s %s" % (dirs["phpDepsTar"], " ".join(PHP_DEPS_DIRS)),
                ],
                "failure": "ignore",
            },
            {
                "name": "upload-php-deps-cache",
                "image": MINIO_MC,
                "environment": MINIO_MC_ENV,
                "commands": [
                    ". ./.env",
                    "if $PHP_DEPS_CACHE_FOUND; then exit 0; fi",
                    phpDepsHashCommand(),
                    "mc alias set s3 $MC_HOST $AWS_ACCESS_KEY_ID $AWS_SECRET_ACCESS_KEY",
                    "mc cp %s %s/" % (dirs["phpDepsTar"], cache_path),
                ],
                "failure": "ignore",
            },
        ],
        "when": apiTestTrigger(ctx),
    }]

def restorePhpDepsCache():
    """restorePhpDepsCache restores the PHP dependencies that cachePhpDeps cached

    'make test-acceptance-api' still runs composer, which then finds everything installed
    and downloads nothing. Without a cache, composer installs the dependencies as before.

    Returns:
      the steps
    """
    restore_dirs = " ".join(PHP_DEPS_DIRS)
    return [{
        "name": "restore-php-deps-cache",
        "image": MINIO_MC,
        "environment": MINIO_MC_ENV,
        "commands": [
            phpDepsHashCommand(),
            "mc alias set s3 $MC_HOST $AWS_ACCESS_KEY_ID $AWS_SECRET_ACCESS_KEY",
            "if mc cp s3/$CACHE_BUCKET/opencloud/php-deps/$PHP_DEPS_HASH/%s . && tar -xzf %s; then echo '[INFO] restored the PHP dependencies'; else echo '[WARN] no cached PHP dependencies, composer installs them'; rm -rf %s; fi" % (dirs["phpDepsTar"], dirs["phpDepsTar"], restore_dirs),
            "rm -f %s" % dirs["phpDepsTar"],
        ],
        # without the cache, composer installs the dependencies as before
        "failure": "ignore",
    }]

def testOpencloud(ctx):
    steps = evaluateWorkflowStep(ctx) + restoreGoBinCache() + makeGoGenerate("") + [
        {
            "name": "golangci-lint",
            "image": OC_CI_GOLANG,
            "commands": [
                "mkdir -p cache/checkstyle",
                "make ci-golangci-lint",
                "mv checkstyle.xml cache/checkstyle/checkstyle.xml",
            ],
            "environment": CI_HTTP_PROXY_ENV,
        },
    ] + waitForOpenSearch() + waitForImagor() + [
        {
            "name": "test",
            "image": OC_CI_GOLANG,
            "environment": {
                "SEARCH_ENGINE_OPEN_SEARCH_CLIENT_ADDRESSES": "http://open-search:9200",
                "THUMBNAILS_PARITY_IMAGOR_URL": "http://imagor:8000",
                "THUMBNAILS_PARITY_IMAGOR_MAGICK_URL": "http://imagor-magick:8000",
            },
            "commands": [
                # Run the tests as a regular user, as OpenCloud runs in production (uid 1000
                # in its container image): root bypasses file permissions, so tests that
                # depend on them can pass as root and fail for everyone else, and some
                # tests skip themselves as root.
                "adduser -D -u 1000 tester",
                "chown -R tester:tester /go",
                "su tester -c 'HOME=/home/tester make test'",
                "mv coverage.out unit.coverage.out",
            ],
        },
    ] + codacyCoverageStep(ctx, "unit.coverage.out")

    pipeline = {
        "name": "test-lint-unit",
        "steps": steps,
        "services": openSearchService() + imagorServices(),
        "when": unitTestTrigger(ctx),
        "depends_on": getPipelineNames(getGoBinForTesting(ctx)),
        "workspace": workspace,
    }

    prefixStepCommands(pipeline, [
        ". ./.woodpecker.env",
        "mkdir -p cache",
        '[ "$SKIP_WORKFLOW" = "true" ] && exit 0',
    ])
    return [pipeline]

def codacyCoverageStep(ctx, report):
    if not profile(ctx)["codacy"]:
        return []
    return [{
        "name": "codacy-coverage",
        "image": CODACY_COVERAGE_REPORTER,
        "environment": CODACY_ENV,
        "commands": [
            # partial: codacyCoverage sends the final report
            "/app/codacy-coverage-reporter report --partial --force-coverage-parser go -r %s" % report,
        ],
    }]

def codacyCoverage(ctx):
    """codacyCoverage tells Codacy that it has the whole coverage of a commit

    The unit tests of opencloud and the unit and integration tests of reva each send
    their coverage as a partial report, and Codacy combines them when it gets the final
    one. That is only sent when all of them passed: with a part missing, the coverage
    would seem to have dropped.

    Args:
      ctx: woodpecker context

    Returns:
      the pipeline, or none without Codacy
    """
    if not profile(ctx)["codacy"]:
        return []
    pipeline = {
        "name": "codacy-coverage",
        "steps": evaluateWorkflowStep(ctx) + [
            {
                "name": "codacy-coverage-final",
                "image": CODACY_COVERAGE_REPORTER,
                "environment": CODACY_ENV,
                "commands": [
                    "/app/codacy-coverage-reporter final",
                ],
            },
        ],
        "depends_on": getPipelineNames(testOpencloud(ctx) + testRevaUnit(ctx) + testRevaIntegration(ctx)),
        "when": unitTestTrigger(ctx),
    }
    prefixStepCommands(pipeline, [
        ". ./.woodpecker.env",
        '[ "$SKIP_WORKFLOW" = "true" ] && exit 0',
    ])
    return [pipeline]

# The tests of reva run as a regular user, as OpenCloud runs in production (uid 1000 in
# its container image): root bypasses file permissions, so tests that depend on them can
# pass as root and fail for everyone else, and some tests skip themselves as root.
REVA_TESTER_COMMANDS = [
    "useradd --create-home --uid 1000 tester",
    "chown -R tester:tester /go",
]
REVA_AS_TESTER = "setpriv --reuid=tester --regid=tester --init-groups env HOME=/home/tester"

# mocks and generated code are not part of the coverage
REVA_COVERAGE_FILTER = "grep -v -E '/mocks/|/cs3mocks/|\\.pb\\.go:'"

def revaPipeline(ctx, name, steps, depends_on = []):
    """revaPipeline returns a pipeline that lints or tests reva

    Like the other test pipelines, it does nothing when it passed in an earlier run of
    the same commit.

    Args:
      ctx: woodpecker context
      name: name of the pipeline
      steps: steps of the pipeline
      depends_on: pipelines that must have finished before

    Returns:
      the pipeline
    """
    pipeline = {
        "name": name,
        "steps": evaluateWorkflowStep(ctx) + steps,
        "depends_on": getPipelineNames(depends_on),
        "when": unitTestTrigger(ctx),
        "workspace": workspace,
    }
    prefixStepCommands(pipeline, [
        ". ./.woodpecker.env",
        '[ "$SKIP_WORKFLOW" = "true" ] && exit 0',
    ])
    return [pipeline]

def lintReva(ctx):
    steps = restoreGoBinCache() + [
        {
            "name": "generate",
            "image": OC_CI_GOLANG,
            "environment": CI_HTTP_PROXY_ENV,
            "commands": [
                "make -C reva go-generate",
                # the mocks in the repository are the generated ones
                "git diff --exit-code -- reva",
            ],
        },
        {
            "name": "golangci-lint",
            "image": OC_CI_GOLANG,
            "environment": dict(
                CI_HTTP_PROXY_ENV,
                # The 450s default of `make lint` is too short on busy agents.
                GOLANGCI_LINT_TIMEOUT = "15m",
            ),
            "commands": [
                "make -C reva lint",
            ],
        },
    ]
    return revaPipeline(ctx, "lint-reva", steps, getGoBinForTesting(ctx))

def revaTestPipelines(ctx):
    return testRevaUnit(ctx) + testRevaIntegration(ctx) + testRevaBenchmark(ctx)

def testRevaUnit(ctx):
    steps = [
        {
            "name": "test",
            "image": DOCKER_GOLANG,
            "environment": CI_HTTP_PROXY_ENV,
            "commands": [
                # for the posix storage driver
                "apt-get update -qq && apt-get install -y inotify-tools",
            ] + REVA_TESTER_COMMANDS + [
                "%s make -C reva test" % REVA_AS_TESTER,
                "%s reva/coverage.out > reva-unit.coverage.out" % REVA_COVERAGE_FILTER,
            ],
        },
    ] + codacyCoverageStep(ctx, "reva-unit.coverage.out")
    return revaPipeline(ctx, "test-reva-unit", steps)

def testRevaIntegration(ctx):
    steps = [
        {
            "name": "build-revad",
            "image": DOCKER_GOLANG,
            "environment": CI_HTTP_PROXY_ENV,
            "commands": [
                # a coverage build, revad writes what the tests cover into GOCOVERDIR when it stops
                "cd reva && go build -cover -coverpkg=github.com/opencloud-eu/opencloud/reva/... -o ./cmd/revad/revad ./cmd/revad",
            ],
        },
        {
            "name": "test",
            "image": DOCKER_GOLANG,
            "environment": CI_HTTP_PROXY_ENV,
            "commands": [
                "export GOCOVERDIR=$CI_WORKSPACE/covdata && mkdir -p $GOCOVERDIR",
            ] + REVA_TESTER_COMMANDS + [
                "cd reva/tests/integration && %s go test -race ./... -timeout 15m" % REVA_AS_TESTER,
                "cd $CI_WORKSPACE && go tool covdata textfmt -i=covdata -o integration.coverage.out",
                "%s integration.coverage.out > reva-integration.coverage.out" % REVA_COVERAGE_FILTER,
            ],
        },
    ] + codacyCoverageStep(ctx, "reva-integration.coverage.out")
    return revaPipeline(ctx, "test-reva-integration", steps)

def testRevaBenchmark(ctx):
    steps = [
        {
            "name": "test",
            "image": DOCKER_GOLANG,
            "environment": CI_HTTP_PROXY_ENV,
            "commands": REVA_TESTER_COMMANDS + [
                "%s make -C reva test-benchmark" % REVA_AS_TESTER,
            ],
        },
    ]
    return revaPipeline(ctx, "test-reva-benchmark", steps)

def scanOpencloud(ctx):
    steps = restoreGoBinCache() + makeGoGenerate("") + [
        {
            "name": "govulncheck",
            "image": OC_CI_GOLANG,
            "commands": [
                "make govulncheck",
            ],
            "environment": CI_HTTP_PROXY_ENV,
        },
    ]

    return {
        "name": "go-vulnerability-scanning",
        "steps": steps,
        "when": [
            event["base"],
            event["cron"],
            {
                "event": "pull_request",
                "path": {
                    "exclude": skipIfUnchanged(ctx, "acceptance-tests"),
                },
            },
        ],
        "depends_on": getPipelineNames(getGoBinForTesting(ctx)),
        "workspace": workspace,
    }

def buildOpencloudBinaryForTesting(ctx):
    pipeline = {
        "name": "build-opencloud-for-testing",
        "steps": savePipelineInfoStep(ctx) +
                 makeNodeGenerate("") +
                 makeGoGenerate("") +
                 build() +
                 rebuildBuildArtifactCache(ctx, dirs["opencloudBinArtifact"], dirs["opencloudBinPath"]),
        "when": [
            event["base"],
            event["cron"],
            event["pull_request"],
        ],
        "workspace": workspace,
    }
    return [pipeline]

def checkTestSuitesInExpectedFailures(ctx):
    return [{
        "name": "check-suites-in-expected-failures",
        "steps": [
            {
                "name": "check-suites",
                "image": OC_CI_ALPINE,
                "commands": [
                    "%s/tests/acceptance/check-deleted-suites-in-expected-failure.sh" % dirs["base"],
                ],
            },
        ],
        "when": [
            event["base"],
            event["cron"],
            {
                "event": "pull_request",
                "path": {
                    "exclude": skipIfUnchanged(ctx, "acceptance-tests"),
                },
            },
        ],
    }]

def checkGherkinLint(ctx):
    return [{
        "name": "check-gherkin-standard",
        "steps": [
            {
                "name": "lint-feature-files",
                "image": OC_CI_NODEJS_ALPINE,
                "commands": [
                    "npm install -g @gherlint/gherlint@1.1.0",
                    "make test-gherkin-lint",
                ],
            },
        ],
        "when": [
            event["base"],
            event["cron"],
            {
                "event": "pull_request",
                "path": {
                    "exclude": skipIfUnchanged(ctx, "lint"),
                },
            },
        ],
    }]

def codestyle(ctx):
    pipelines = []

    if "codestyle" not in config:
        return []

    default = {
        "phpVersions": [DEFAULT_PHP_VERSION],
    }

    if "defaults" in config:
        if "codestyle" in config["defaults"]:
            for item in config["defaults"]["codestyle"]:
                default[item] = config["defaults"]["codestyle"][item]

    codestyleConfig = config["codestyle"]

    if type(codestyleConfig) == "bool":
        if codestyleConfig:
            # the config has 'codestyle' true, so specify an empty dict that will get the defaults
            codestyleConfig = {}
        else:
            return pipelines

    if len(codestyleConfig) == 0:
        # 'codestyle' is an empty dict, so specify a single section that will get the defaults
        codestyleConfig = {"doDefault": {}}

    for category, matrix in codestyleConfig.items():
        params = {}
        for item in default:
            params[item] = matrix[item] if item in matrix else default[item]

        for phpVersion in params["phpVersions"]:
            name = "coding-standard-php%s" % phpVersion

            result = {
                "name": name,
                "steps": [
                    {
                        "name": "php-style",
                        "image": OC_CI_PHP % phpVersion,
                        "commands": [
                            "make test-php-style",
                        ],
                    },
                    {
                        "name": "check-env-var-annotations",
                        "image": OC_CI_PHP % phpVersion,
                        "commands": [
                            "make check-env-var-annotations",
                        ],
                    },
                ],
                "depends_on": [],
                "when": [
                    event["base"],
                    event["cron"],
                    {
                        "event": "pull_request",
                        "path": {
                            "exclude": skipIfUnchanged(ctx, "lint"),
                        },
                    },
                ],
            }

            pipelines.append(result)

    return pipelines

def isFullRun(ctx):
    """isFullRun returns whether this is the nightly run or a pull request with [full-ci]"""
    return ctx.build.event == "cron" or "full-ci" in ctx.build.title.lower()

def storagesFromTitle(ctx):
    """storagesFromTitle returns the storages named in the title, e.g. [decomposeds3]"""
    title = ctx.build.title.lower()
    return [storage for storage in STORAGES if "[%s]" % storage in title]

def testStorages(ctx, storage_independent = False):
    """testStorages returns the storages that a test runs on, see STORAGES"""
    if isFullRun(ctx):
        storages = list(STORAGES.keys())
    else:
        storages = storagesFromTitle(ctx) or [DEFAULT_STORAGE]
    if storage_independent:
        storages = [storage for storage in storages if STORAGES[storage]["allSuites"]] or [DEFAULT_STORAGE]
    return storages

def testOptions(ctx, storage, kind):
    """testOptions returns the options of the "api" or "e2e" tests on the storage"""
    options = []

    # not repeated in the nightly run
    if ctx.build.event != "cron" and storage == DEFAULT_STORAGE:
        options.append("plain")

    if isFullRun(ctx) or storage in storagesFromTitle(ctx):
        options += [option for option in STORAGES[storage][kind + "Options"] if option not in options]
    if ctx.build.event != "cron":
        options = [option for option in options if option not in NIGHTLY_ONLY_OPTIONS]
    return options

def e2eStorages(ctx):
    """e2eStorages returns the storages that the e2e tests run on

    The e2e tests test web, not the storage: on DEFAULT_STORAGE when the storages of the run
    have no e2eOptions, e.g. for [decomposeds3] in the title.
    """
    return [storage for storage in testStorages(ctx) if STORAGES[storage]["e2eOptions"]] or [DEFAULT_STORAGE]

def e2eWatchFs(ctx, storage, in_pull_requests = True):
    """e2eWatchFs returns the values of STORAGE_USERS_POSIX_WATCH_FS for the e2e tests

    in_pull_requests: False for tests that the pull requests don't run
    """
    options = testOptions(ctx, storage, "e2e")
    watch_fs = []
    if "plain" in options or not in_pull_requests:
        watch_fs.append(False)
    if "watchfs" in options:
        watch_fs.append(True)
    return watch_fs

def testPipelineName(storage, name, matrix = {}):
    """testPipelineName returns e.g. "s3-api-spaces": the storage first, so that cut names show it"""
    parts = [STORAGES[storage]["label"]]
    if matrix.get("openSearch", False):
        parts.append("opensearch")
    elif matrix.get("enableWatchFs", False):
        parts.append("watchfs")
    elif matrix.get("withRemotePhp", False):
        parts.append("rphp")
    parts.append(name)
    return "-".join(parts)

def storageOrder(pipeline):
    """storageOrder returns the position of the storage of the pipeline in STORAGES"""
    for i, storage in enumerate(STORAGES):
        if pipeline["name"].startswith(STORAGES[storage]["label"] + "-"):
            return i
    return len(STORAGES)

def scenariosStorage(storage):
    """scenariosStorage returns the storage whose skip tags and expected failures apply"""
    return "decomposed" if storage == "decomposeds3" else storage

def storageServices(storage):
    """storageServices returns the services that the storage needs"""
    return cephService() if storage == "decomposeds3" else []

def waitForStorage(storage):
    """waitForStorage returns the steps that wait for the services of storageServices"""
    return waitForServices("ceph", ["ceph:8080"]) if storage == "decomposeds3" else []

def decomposedS3Environment():
    """decomposedS3Environment returns the settings of decomposeds3 for cephService()"""
    return {
        "STORAGE_USERS_DECOMPOSEDS3_ENDPOINT": "http://ceph:8080",
        "STORAGE_USERS_DECOMPOSEDS3_REGION": "default",
        "STORAGE_USERS_DECOMPOSEDS3_ACCESS_KEY": "test",
        "STORAGE_USERS_DECOMPOSEDS3_SECRET_KEY": "test",
        "STORAGE_USERS_DECOMPOSEDS3_BUCKET": "test",
    }

def cs3ApiTests(ctx, storage):
    pipeline = {
        "name": testPipelineName(storage, "cs3api"),
        "steps": evaluateWorkflowStep(ctx) +
                 restoreBuildArtifactCache(ctx, dirs["opencloudBinArtifact"], dirs["opencloudBinPath"]) +
                 waitForStorage(storage) +
                 # the validator reads a file right after uploading it, which fails while postprocessing is still running
                 opencloudServer(storage, deploy_type = "cs3api_validator", extra_server_environment = {"OC_ASYNC_UPLOADS": False}) +
                 [
                     {
                         "name": "cs3ApiTests",
                         "image": OC_CS3_API_VALIDATOR,
                         "environment": {},
                         "commands": [
                             "apk --no-cache add curl",
                             "curl '%s/graph/v1.0/users' -k -X POST  --data-raw '{\"onPremisesSamAccountName\":\"marie\",\"displayName\":\"Marie Curie\",\"mail\":\"marie@opencloud.eu\",\"passwordProfile\":{\"password\":\"radioactivity\"}}' -uadmin:admin" % OC_URL,
                             "/usr/bin/cs3api-validator /var/lib/cs3api-validator --endpoint=%s:9142" % OC_SERVER_NAME,
                         ],
                     },
                 ],
        "services": storageServices(storage),
        "depends_on": getPipelineNames(buildOpencloudBinaryForTesting(ctx)),
        "when": [
            event["base"],
            event["cron"],
            {
                "event": "pull_request",
                "path": {
                    "exclude": skipIfUnchanged(ctx, "acceptance-tests"),
                },
            },
        ],
    }
    prefixStepCommands(pipeline, [
        ". ./.woodpecker.env",
        '[ "$SKIP_WORKFLOW" = "true" ] && exit 0',
    ])
    return [pipeline]

def wopiValidatorTests(ctx, storage, wopiServerType):
    testgroups = [
        "BaseWopiViewing",
        "CheckFileInfoSchema",
        "EditFlows",
        "Locks",
        "AccessTokens",
        "GetLock",
        "ExtendedLockLength",
        "FileVersion",
        "Features",
    ]
    builtinOnlyTestGroups = [
        "PutRelativeFile",
        "RenameFileIfCreateChildFileIsNotSupported",
    ]

    validatorTests = []

    # the validator reads a file right after writing it, which fails while postprocessing is still running
    extra_server_environment = {"OC_ASYNC_UPLOADS": False}

    if wopiServerType == "cs3":
        wopiServer = [
            {
                "name": "wopi-fakeoffice",
                "image": "cs3org/wopiserver:v10.4.0",
                "detach": True,
                "commands": [
                    "cp %s/tests/config/woodpecker/wopiserver.conf /etc/wopi/wopiserver.conf" % (dirs["base"]),
                    "echo 123 > /etc/wopi/wopisecret",
                    "/app/wopiserver.py",
                ],
            },
        ]
    else:
        extra_server_environment["OC_EXCLUDE_RUN_SERVICES"] = "app-provider"

        wopiServer = wopiCollaborationService("fakeoffice")

    for testgroup in testgroups:
        validatorTests.append({
            "name": "wopiValidatorTests-%s" % testgroup,
            "image": OC_CI_WOPI_VALIDATOR,
            "commands": [
                "export WOPI_TOKEN=$(cat accesstoken)",
                "echo $WOPI_TOKEN",
                "export WOPI_TTL=$(cat accesstokenttl)",
                "echo $WOPI_TTL",
                "export WOPI_SRC=$(cat wopisrc)",
                "echo $WOPI_SRC",
                "cd /app",
                "/app/Microsoft.Office.WopiValidator -t $WOPI_TOKEN -w $WOPI_SRC -l $WOPI_TTL --testgroup %s" % testgroup,
            ],
        })
    if wopiServerType == "builtin":
        for builtinOnlyGroup in builtinOnlyTestGroups:
            validatorTests.append({
                "name": "wopiValidatorTests-%s" % builtinOnlyGroup,
                "image": OC_CI_WOPI_VALIDATOR,
                "commands": [
                    "export WOPI_TOKEN=$(cat accesstoken)",
                    "echo $WOPI_TOKEN",
                    "export WOPI_TTL=$(cat accesstokenttl)",
                    "echo $WOPI_TTL",
                    "export WOPI_SRC=$(cat wopisrc)",
                    "echo $WOPI_SRC",
                    "cd /app",
                    "/app/Microsoft.Office.WopiValidator -s -t $WOPI_TOKEN -w $WOPI_SRC -l $WOPI_TTL --testgroup %s" % builtinOnlyGroup,
                ],
            })

    pipeline = {
        "name": testPipelineName(storage, "wopi-%s" % wopiServerType),
        "services": fakeOffice() + storageServices(storage),
        "steps": evaluateWorkflowStep(ctx) +
                 restoreBuildArtifactCache(ctx, dirs["opencloudBinArtifact"], dirs["opencloudBinPath"]) +
                 waitForServices("fake-office", ["fakeoffice:8080"]) +
                 waitForStorage(storage) +
                 opencloudServer(storage, deploy_type = "wopi_validator", extra_server_environment = extra_server_environment) +
                 wopiServer +
                 waitForServices("wopi-fakeoffice", ["wopi-fakeoffice:9300"]) +
                 [
                     {
                         "name": "prepare-test-file",
                         "image": OC_CI_ALPINE,
                         "environment": {},
                         "commands": [
                             "curl -v -X PUT '%s/remote.php/webdav/test.wopitest' -k --fail --retry-connrefused --retry 7 --retry-all-errors -u admin:admin -D headers.txt" % OC_URL,
                             "cat headers.txt",
                             "export FILE_ID=$(cat headers.txt | sed -n -e 's/^.*oc-fileid: //Ip')",
                             "export URL=\"%s/app/open?app_name=FakeOffice&file_id=$FILE_ID\"" % OC_URL,
                             "export URL=$(echo $URL | tr -d '[:cntrl:]')",
                             "curl -v -X POST \"$URL\" -k --fail --retry-connrefused --retry 7 --retry-all-errors -u admin:admin > open.json",
                             "cat open.json",
                             "cat open.json | jq .form_parameters.access_token | tr -d '\"' > accesstoken",
                             "cat open.json | jq .form_parameters.access_token_ttl | tr -d '\"' > accesstokenttl",
                             "echo -n 'http://wopi-fakeoffice:9300/wopi/files/' > wopisrc",
                             "cat open.json | jq .app_url | sed -n -e 's/^.*files%2F//p' | tr -d '\"' >> wopisrc",
                         ],
                     },
                 ] +
                 validatorTests,
        "depends_on": getPipelineNames(buildOpencloudBinaryForTesting(ctx)),
        "when": [
            event["base"],
            event["cron"],
            {
                "event": "pull_request",
                "path": {
                    "exclude": skipIfUnchanged(ctx, "acceptance-tests"),
                },
            },
        ],
    }
    prefixStepCommands(pipeline, [
        ". ./.woodpecker.env",
        '[ "$SKIP_WORKFLOW" = "true" ] && exit 0',
    ])
    return [pipeline]

def build_api_test_workflow_matrix(ctx, storage, suite_cfg):
    """build_api_test_workflow_matrix returns the options of the API tests of a suite on the storage

    A suite that sets withRemotePhp or enableWatchFs skips the options that set it differently,
    a storageIndependent suite skips "watchfs". So a suite may get none in the nightly run,
    which doesn't repeat "plain": the pull requests run it.
    """
    overrides = {}
    for setting in ["withRemotePhp", "enableWatchFs"]:
        if setting in suite_cfg:
            overrides[setting] = suite_cfg[setting]

    options = testOptions(ctx, storage, "api")
    workflow_matrices = []
    for name in options:
        if name == "watchfs" and suite_cfg.get("storageIndependent", False):
            continue
        option = dict(API_TEST_OPTIONS[name])
        if dict(option, **overrides) == option:
            workflow_matrices.append(dict(option, openSearch = False))

    # OpenSearch doesn't depend on the storage: only in the pull requests
    if storage == DEFAULT_STORAGE and "plain" in options and suite_cfg.get("openSearch", False):
        workflow_matrices.append({
            "withRemotePhp": False,
            "enableWatchFs": False,
            "openSearch": True,
        })
    return workflow_matrices

def localApiTestPipeline(ctx):
    pipelines = []

    defaults = {
        "suites": {},
        "skip": False,
        "extraTestEnvironment": {},
        "extraServerEnvironment": {},
        "storageIndependent": False,
        "emailNeeded": False,
        "antivirusNeeded": False,
        "tikaNeeded": False,
        "federationServer": False,
        "collaborationServiceNeeded": False,
        "extraCollaborationEnvironment": {},
        "withRemotePhp": False,
        "enableWatchFs": False,
        "ldapNeeded": False,
        "openSearch": False,
    }

    if "localApiTests" in config:
        for name, matrix in config["localApiTests"].items():
            if "skip" not in matrix or not matrix["skip"]:
                params = {}
                for item in defaults:
                    params[item] = matrix[item] if item in matrix else defaults[item]

                for storage in testStorages(ctx, params["storageIndependent"]):
                    matrices = build_api_test_workflow_matrix(ctx, storage, matrix)
                    for m in matrices:
                        run_with_remote_php = m["withRemotePhp"]
                        run_with_watch_fs = m["enableWatchFs"]
                        run_with_open_search = m["openSearch"]

                        pipeline_name = testPipelineName(storage, name if name.startswith("cli") else "api-%s" % name, m)

                        server_environment = dict(params["extraServerEnvironment"])
                        if run_with_open_search:
                            server_environment["SEARCH_ENGINE_TYPE"] = "open-search"
                            server_environment["SEARCH_ENGINE_OPEN_SEARCH_CLIENT_ADDRESSES"] = "http://open-search:9200"

                        pipeline = {
                            "name": pipeline_name,
                            "steps": evaluateWorkflowStep(ctx) + restoreBuildArtifactCache(ctx, dirs["opencloudBinArtifact"], dirs["opencloudBinPath"]) +
                                     (tikaService() if params["tikaNeeded"] else []) +
                                     (waitForOpenSearch() if run_with_open_search else []) +
                                     (waitForWebOffices(["https://collabora:9980", "https://onlyoffice", "http://fakeoffice:8080"]) if params["collaborationServiceNeeded"] else []) +
                                     (waitForClamavService() if params["antivirusNeeded"] else []) +
                                     (waitForEmailService() if params["emailNeeded"] else []) +
                                     (ldapService() if params["ldapNeeded"] else []) +
                                     (waitForLdapService() if params["ldapNeeded"] else []) +
                                     waitForStorage(storage) +
                                     opencloudServer(
                                         storage,
                                         extra_server_environment = server_environment,
                                         with_wrapper = True,
                                         tika_enabled = params["tikaNeeded"],
                                         watch_fs_enabled = run_with_watch_fs,
                                     ) +
                                     (opencloudServer(storage, deploy_type = "federation", extra_server_environment = params["extraServerEnvironment"], watch_fs_enabled = run_with_watch_fs) if params["federationServer"] else []) +
                                     ((wopiCollaborationService("fakeoffice") + wopiCollaborationService("collabora") + wopiCollaborationService("onlyoffice")) if params["collaborationServiceNeeded"] else []) +
                                     (openCloudHealthCheck("wopi", ["wopi-collabora:9304", "wopi-onlyoffice:9304", "wopi-fakeoffice:9304"]) if params["collaborationServiceNeeded"] else []) +
                                     restorePhpDepsCache() +
                                     localApiTest(params["suites"], storage, params["extraTestEnvironment"], run_with_remote_php) +
                                     logRequests(),
                            "services": (emailService() if params["emailNeeded"] else []) +
                                        (clamavService() if params["antivirusNeeded"] else []) +
                                        (openSearchService() if run_with_open_search else []) +
                                        ((fakeOffice() + collaboraService() + onlyofficeService()) if params["collaborationServiceNeeded"] else []) +
                                        storageServices(storage),
                            "depends_on": getPipelineNames(buildOpencloudBinaryForTesting(ctx) + cachePhpDeps(ctx)),
                            "when": apiTestTrigger(ctx),
                        }
                        prefixStepCommands(pipeline, [
                            ". ./.woodpecker.env",
                            '[ "$SKIP_WORKFLOW" = "true" ] && exit 0',
                        ])
                        pipelines.append(pipeline)
    return pipelines

def localApiTest(suites, storage = "decomposed", extra_environment = {}, with_remote_php = False):
    test_dir = "%s/tests/acceptance" % dirs["base"]
    expected_failures_file = "%s/expected-failures-%s-storage.md" % (test_dir, scenariosStorage(storage))

    environment = {
        "TEST_SERVER_URL": OC_URL,
        "TEST_SERVER_FED_URL": OC_FED_URL,
        "SEND_SCENARIO_LINE_REFERENCES": True,
        "STORAGE_DRIVER": storage,
        "BEHAT_SUITES": ",".join(suites),
        "BEHAT_FILTER_TAGS": "~@skip&&~@skipOnOpencloud-%s-Storage" % scenariosStorage(storage),
        "EXPECTED_FAILURES_FILE": expected_failures_file,
        "UPLOAD_DELETE_WAIT_TIME": "1" if storage == "owncloud" else 0,
        "OC_WRAPPER_URL": "http://%s:5200" % OC_SERVER_NAME,
        "WITH_REMOTE_PHP": with_remote_php,
        "COLLABORATION_SERVICE_URL": "http://wopi-fakeoffice:9300",
        # the tests change the storage through the ocwrapper, in the server's container,
        # so they need the server's paths, not those of their own home directory
        "OC_BASE_DATA_PATH": "%s/.opencloud" % OC_SERVER_HOME,
        "OC_STORAGE_PATH": "%s/.opencloud/storage/users" % OC_SERVER_HOME,
        "USE_BEARER_TOKEN": True,
    }

    for item in extra_environment:
        environment[item] = extra_environment[item]

    commands = []

    # Merge expected failures
    if not with_remote_php:
        commands.append("cat %s/expected-failures-without-remotephp.md >> %s" % (test_dir, expected_failures_file))

    # Run tests
    commands.append("make -C %s test-acceptance-api" % (dirs["base"]))

    return [{
        "name": "api-tests",
        "image": OC_CI_PHP % DEFAULT_PHP_VERSION,
        "environment": environment,
        "commands": commands,
    }]

def coreApiTestPipeline(ctx):
    defaults = {
        "withRemotePhp": False,
        "enableWatchFs": False,
        "numberOfParts": 7,
        "skipExceptParts": [],
        "skip": False,
    }

    pipelines = []
    if "coreApiTests" in config:
        matrix = config["coreApiTests"]
        if matrix["skip"]:
            return pipelines

        params = {}
        for item in defaults:
            params[item] = matrix[item] if item in matrix else defaults[item]

        debugParts = params["skipExceptParts"]
        debugPartsEnabled = (len(debugParts) != 0)

        for storage in testStorages(ctx):
            for runPart in range(1, params["numberOfParts"] + 1):
                matrices = build_api_test_workflow_matrix(ctx, storage, matrix)
                for m in matrices:
                    run_with_remote_php = m["withRemotePhp"]
                    run_with_watch_fs = m["enableWatchFs"]
                    if not debugPartsEnabled or (debugPartsEnabled and runPart in debugParts):
                        pipeline_name = testPipelineName(storage, "core-%s" % runPart, m)

                        pipeline = {
                            "name": pipeline_name,
                            "steps": evaluateWorkflowStep(ctx) +
                                     restoreBuildArtifactCache(ctx, dirs["opencloudBinArtifact"], dirs["opencloudBinPath"]) +
                                     waitForStorage(storage) +
                                     opencloudServer(
                                         storage,
                                         with_wrapper = True,
                                         watch_fs_enabled = run_with_watch_fs,
                                     ) +
                                     restorePhpDepsCache() +
                                     coreApiTest(
                                         runPart,
                                         params["numberOfParts"],
                                         run_with_remote_php,
                                         storage,
                                     ) +
                                     logRequests(),
                            "services": storageServices(storage) + (redisForOCStorage(storage) or []),
                            "depends_on": getPipelineNames(buildOpencloudBinaryForTesting(ctx) + cachePhpDeps(ctx)),
                            "when": apiTestTrigger(ctx),
                        }
                        prefixStepCommands(pipeline, [
                            ". ./.woodpecker.env",
                            '[ "$SKIP_WORKFLOW" = "true" ] && exit 0',
                        ])
                        pipelines.append(pipeline)
    return pipelines

def coreApiTest(part_number = 1, number_of_parts = 1, with_remote_php = False, storage = "posix"):
    scenarios_storage = scenariosStorage(storage)
    filter_tags = "~@skipOnOpencloud-%s-Storage" % scenarios_storage
    test_dir = "%s/tests/acceptance" % dirs["base"]
    expected_failures_file = "%s/expected-failures-%s-storage.md" % (test_dir, scenarios_storage)

    return [{
        "name": "api-tests",
        "image": OC_CI_PHP % DEFAULT_PHP_VERSION,
        "environment": {
            "TEST_SERVER_URL": OC_URL,
            "OC_REVA_DATA_ROOT": "%s" % (dirs["opencloudRevaDataRoot"] if storage == "owncloud" else ""),
            "SEND_SCENARIO_LINE_REFERENCES": True,
            "STORAGE_DRIVER": storage,
            "BEHAT_FILTER_TAGS": filter_tags,
            "DIVIDE_INTO_NUM_PARTS": number_of_parts,
            "RUN_PART": part_number,
            "ACCEPTANCE_TEST_TYPE": "core-api",
            "EXPECTED_FAILURES_FILE": expected_failures_file,
            "UPLOAD_DELETE_WAIT_TIME": "1" if storage == "owncloud" else 0,
            "OC_WRAPPER_URL": "http://%s:5200" % OC_SERVER_NAME,
            "WITH_REMOTE_PHP": with_remote_php,
        },
        "commands": [
            # merge the expected failures
            "" if with_remote_php else "cat %s/expected-failures-without-remotephp.md >> %s" % (test_dir, expected_failures_file),
            "make -C %s test-acceptance-api" % (dirs["base"]),
        ],
    }]

def e2eTestPipeline(ctx):
    defaults = {
        "skip": False,
        "suites": [],
        "tikaNeeded": False,
        "reportTracing": False,
        "openSearch": False,
    }

    extra_server_environment = {
        "OC_PASSWORD_POLICY_BANNED_PASSWORDS_LIST": "%s" % dirs["bannedPasswordList"],
        "OC_SHOW_USER_EMAIL_IN_RESULTS": True,
        # Needed for enabling all roles
        "GRAPH_AVAILABLE_ROLES": "%s" % GRAPH_AVAILABLE_ROLES,
        # keep the indexed content as written, the e2e tests check the found content in the search
        "SEARCH_EXTRACTOR_TIKA_CLEAN_STOP_WORDS": False,
    }

    e2e_trigger = [
        event["base"],
        event["cron"],
        {
            "event": "pull_request",
            "path": {
                "exclude": skipIfUnchanged(ctx, "e2e-tests"),
            },
        },
        {
            "event": "tag",
            "ref": "refs/tags/**",
        },
    ]

    pipelines = []

    if "skip-e2e" in ctx.build.title.lower() or ctx.build.event == "tag":
        return []

    for name, suite in config["e2eTests"].items():
        if "skip" in suite and suite["skip"]:
            continue

        params = {}
        for item in defaults:
            params[item] = suite[item] if item in suite else defaults[item]

        if "with-tracing" in ctx.build.title.lower():
            params["reportTracing"] = True

        e2e_args = " ".join(params["suites"]) if params["suites"] else ""

        # OpenSearch doesn't depend on the storage: only in the pull requests, without watchfs
        run_with_open_search = params["openSearch"]
        storages = e2eStorages(ctx)
        if run_with_open_search:
            storages = [DEFAULT_STORAGE] if "plain" in testOptions(ctx, DEFAULT_STORAGE, "e2e") else []

        for storage in storages:
            for watch_fs_enabled in ([False] if run_with_open_search else e2eWatchFs(ctx, storage)):
                pipeline_name = testPipelineName(storage, "e2e-%s" % name, {
                    "openSearch": run_with_open_search,
                    "enableWatchFs": watch_fs_enabled,
                })

                server_environment = dict(extra_server_environment)
                if run_with_open_search:
                    server_environment["SEARCH_ENGINE_TYPE"] = "open-search"
                    server_environment["SEARCH_ENGINE_OPEN_SEARCH_CLIENT_ADDRESSES"] = "http://open-search:9200"

                steps = \
                    evaluateWorkflowStep(ctx) + \
                    restoreBuildArtifactCache(ctx, dirs["opencloudBinArtifact"], dirs["opencloudBin"]) + \
                    restoreWebCache() + \
                    restoreWebPnpmCache() + \
                    restoreBrowsersCache() + \
                    (tikaService() if params["tikaNeeded"] else []) + \
                    (waitForOpenSearch() if run_with_open_search else []) + \
                    waitForStorage(storage) + \
                    opencloudServer(
                        storage,
                        extra_server_environment = server_environment,
                        tika_enabled = params["tikaNeeded"],
                        watch_fs_enabled = watch_fs_enabled,
                    ) + \
                    [{
                        "name": "e2e-tests",
                        "image": OC_CI_NODEJS,
                        "environment": {
                            "OC_BASE_URL": OC_DOMAIN,
                            "RETRY": "1",
                            "WEB_UI_CONFIG_FILE": "%s/%s" % (dirs["base"], dirs["opencloudConfig"]),
                            "LOCAL_UPLOAD_DIR": "/uploads",
                            "PLAYWRIGHT_BROWSERS_PATH": "%s/%s" % (dirs["base"], ".playwright"),
                            "SLOW_MO": "300",
                        },
                        "commands": [
                            "cd %s/tests/e2e" % dirs["web"],
                            "pnpm bddgen",
                            "pnpm playwright test %s --project=chromium" % e2e_args,
                        ],
                    }] + \
                    uploadTestArtifacts(ctx, pipeline_name)

                pipeline = {
                    "name": pipeline_name,
                    "steps": steps,
                    "services": (openSearchService() if run_with_open_search else []) + storageServices(storage),
                    "depends_on": getPipelineNames(buildOpencloudBinaryForTesting(ctx) + buildWebCache(ctx)),
                    "when": e2e_trigger,
                }
                prefixStepCommands(pipeline, [
                    ". ./.woodpecker.env",
                    '[ "$SKIP_WORKFLOW" = "true" ] && exit 0',
                ])
                pipelines.append(pipeline)

    return pipelines

def multiServiceE2ePipeline(ctx):
    pipelines = []

    defaults = {
        "skip": False,
        "suites": [],
        "tikaNeeded": False,
        "reportTracing": False,
    }

    e2e_trigger = [
        event["base"],
        event["cron"],
        {
            "event": "pull_request",
            "path": {
                "exclude": skipIfUnchanged(ctx, "e2e-tests"),
            },
        },
    ]

    if "skip-e2e" in ctx.build.title.lower():
        return pipelines

    # run this pipeline only for cron jobs and full-ci PRs
    if not "full-ci" in ctx.build.title.lower() and ctx.build.event != "cron":
        return pipelines

    extra_server_environment = {
        "OC_PASSWORD_POLICY_BANNED_PASSWORDS_LIST": "%s" % dirs["bannedPasswordList"],
        "OC_JWT_SECRET": "some-opencloud-jwt-secret",
        "OC_SERVICE_ACCOUNT_ID": "service-account-id",
        "OC_SERVICE_ACCOUNT_SECRET": "service-account-secret",
        "OC_EXCLUDE_RUN_SERVICES": "storage-users",
        "OC_GATEWAY_GRPC_ADDR": "0.0.0.0:9142",
        "SETTINGS_GRPC_ADDR": "0.0.0.0:9191",
        "GATEWAY_STORAGE_USERS_MOUNT_ID": "storage-users-id",
        "OC_SHOW_USER_EMAIL_IN_RESULTS": True,
        # Needed for enabling all roles
        "GRAPH_AVAILABLE_ROLES": "%s" % GRAPH_AVAILABLE_ROLES,
        # keep the indexed content as written, the e2e tests check the found content in the search
        "SEARCH_EXTRACTOR_TIKA_CLEAN_STOP_WORDS": False,
    }

    storage_users_environment = {
        "OC_CORS_ALLOW_ORIGINS": "%s,https://%s:9201" % (OC_URL, OC_SERVER_NAME),
        "STORAGE_USERS_JWT_SECRET": "some-opencloud-jwt-secret",
        "STORAGE_USERS_MOUNT_ID": "storage-users-id",
        "STORAGE_USERS_SERVICE_ACCOUNT_ID": "service-account-id",
        "STORAGE_USERS_SERVICE_ACCOUNT_SECRET": "service-account-secret",
        "STORAGE_USERS_GATEWAY_GRPC_ADDR": "%s:9142" % OC_SERVER_NAME,
        "STORAGE_USERS_EVENTS_ENDPOINT": "%s:9233" % OC_SERVER_NAME,
        "STORAGE_USERS_DATA_GATEWAY_URL": "%s/data" % OC_URL,
        "OC_CACHE_STORE": "nats-js-kv",
        "OC_CACHE_STORE_NODES": "%s:9233" % OC_SERVER_NAME,
        "MICRO_REGISTRY_ADDRESS": "%s:9233" % OC_SERVER_NAME,
        "OC_BASE_DATA_PATH": dirs["multiServiceOcBaseDataPath"],
    }

    for _, suite in config["e2eMultiService"].items():
        if "skip" in suite and suite["skip"]:
            continue

        params = {}
        for item in defaults:
            params[item] = suite[item] if item in suite else defaults[item]

        e2e_args = " ".join(params["suites"]) if params["suites"] else ""

        if "with-tracing" in ctx.build.title.lower():
            params["reportTracing"] = True

        # only in full runs
        for storage in e2eStorages(ctx):
            for watch_fs_enabled in e2eWatchFs(ctx, storage, in_pull_requests = False):
                pipeline_name = testPipelineName(storage, "e2e-multi-service", {"enableWatchFs": watch_fs_enabled})
                if watch_fs_enabled:
                    extra_server_environment["STORAGE_USERS_POSIX_WATCH_FS"] = True

                steps = \
                    evaluateWorkflowStep(ctx) + \
                    restoreBuildArtifactCache(ctx, dirs["opencloudBinArtifact"], dirs["opencloudBin"]) + \
                    restoreWebCache() + \
                    restoreWebPnpmCache() + \
                    restoreBrowsersCache() + \
                    tikaService() + \
                    waitForStorage(storage) + \
                    opencloudServer(storage, extra_server_environment = extra_server_environment, tika_enabled = params["tikaNeeded"]) + \
                    multiServiceStorageUsers(storage, storage_users_environment) + \
                    [{
                        "name": "e2e-tests",
                        "image": OC_CI_NODEJS,
                        "environment": {
                            "OC_BASE_URL": OC_DOMAIN,
                            "RETRY": "1",
                            "PLAYWRIGHT_BROWSERS_PATH": "%s/%s" % (dirs["base"], ".playwright"),
                        },
                        "commands": [
                            "cd %s/tests/e2e" % dirs["web"],
                            "pnpm bddgen",
                            "pnpm playwright test %s --project=chromium" % e2e_args,
                        ],
                    }] + \
                    uploadTestArtifacts(ctx, pipeline_name)

                pipeline = {
                    "name": pipeline_name,
                    "steps": steps,
                    "services": storageServices(storage),
                    "depends_on": getPipelineNames(buildOpencloudBinaryForTesting(ctx) + buildWebCache(ctx)),
                    "when": e2e_trigger,
                }
                prefixStepCommands(pipeline, [
                    ". ./.woodpecker.env",
                    '[ "$SKIP_WORKFLOW" = "true" ] && exit 0',
                ])
                pipelines.append(pipeline)
    return pipelines

def multiServiceStorageUsers(storage, storage_users_environment):
    """multiServiceStorageUsers returns the steps that start two storage-users services on the storage"""
    environment = dict(storage_users_environment)
    environment["STORAGE_USERS_DRIVER"] = storage
    if storage == "decomposeds3":
        environment.update(decomposedS3Environment())

    services = []
    for name in ["storageusers1", "storageusers2"]:
        service_environment = {
            "STORAGE_USERS_GRPC_ADDR": "%s:9157" % name,
            "STORAGE_USERS_HTTP_ADDR": "%s:9158" % name,
            "STORAGE_USERS_DEBUG_ADDR": "%s:9159" % name,
            "STORAGE_USERS_DATA_SERVER_URL": "http://%s:9158/data" % name,
        }
        service_environment.update(environment)
        services += startOpenCloudService("storage-users", name, service_environment)

    return services + openCloudHealthCheck("storage-users", ["storageusers1:9159", "storageusers2:9159"])

def uploadTestArtifacts(ctx, pipeline_name):
    report = "$ARTIFACTS_BUCKET/web/artifacts/$CI_REPO_NAME/$CI_PIPELINE_NUMBER/%s/playwright-report.zip" % pipeline_name
    if profile(ctx)["artifactsBucket"] == "public":
        show_report = [
            'echo "curl -O $MC_HOST/%s && npx playwright show-report playwright-report.zip"' % report,
        ]
    else:
        # the bucket can't be read anonymously, and a presigned link would show up masked in the log
        show_report = [
            'echo "%s/browser/$ARTIFACTS_BUCKET/web%%2Fartifacts%%2F$CI_REPO_NAME%%2F$CI_PIPELINE_NUMBER%%2F%s%%2F"' % (CACHE_S3_CONSOLE, pipeline_name),
            'echo "download playwright-report.zip, then: npx playwright show-report playwright-report.zip"',
        ]
    return [{
        "name": "upload-test-artifacts",
        "image": MINIO_MC,
        "environment": artifactsEnv(ctx),
        "commands": [
            "mc alias set s3 $MC_HOST $AWS_ACCESS_KEY_ID $AWS_SECRET_ACCESS_KEY",
            "cd %s/tests/e2e/playwright-report && zip -r /tmp/playwright-report.zip ." % dirs["web"],
            "mc cp /tmp/playwright-report.zip s3/%s" % report,
            'echo "=== HTML Report ==="',
        ] + show_report,
        "when": {
            "status": ["failure", "success"],
        },
    }]

def dockerReleases(ctx):
    pipelines = []
    docker_releases = []
    build_type = ""

    # only make realeases on tag events
    if ctx.build.event == "tag":
        tag = ctx.build.ref.replace("refs/tags/v", "").lower()

        # iterate over production tags to see if this is a production release
        is_production = False
        skip_rolling = False
        for prod_tag in config["dockerReleases"]["production"]["tags"]:
            if tag.startswith(prod_tag):
                is_production = True
                skip_rolling = config["dockerReleases"]["production"]["skip_rolling"]
                break

        if is_production:
            docker_releases.append("production")

            # a new production realease is also a rolling release
            # unless skip_rolling is set in the config, i.e. for patch-releases on stable-branch
            if not skip_rolling:
                docker_releases.append("rolling")

        else:
            docker_releases.append("rolling")

        # on non tag events, do daily build
    else:
        docker_releases.append("daily")

    for releaseConfigName in docker_releases:
        repo = config["dockerReleases"][releaseConfigName]["repo"]
        build_type = config["dockerReleases"][releaseConfigName]["build_type"]
        repo_pipelines = []
        repo_pipelines.append(dockerRelease(ctx, repo, build_type))

        # manifest = releaseDockerManifest(ctx, repo, build_type)
        # manifest["depends_on"] = getPipelineNames(repo_pipelines)
        # repo_pipelines.append(manifest)

        readme = releaseDockerReadme(repo, build_type)
        readme["depends_on"] = getPipelineNames(repo_pipelines)
        repo_pipelines.append(readme)

        pipelines.extend(repo_pipelines)

    return pipelines

def privateDailyImage(ctx):
    """privateDailyImage builds the daily image of a private repository and pushes it on a push to main

    Args:
      ctx: woodpecker context

    Returns:
      the pipeline
    """
    image = profile(ctx)["privateDailyImage"]
    build = {
        "context": ".",
        "dockerfile": "opencloud/docker/Dockerfile.multiarch",
        "build_args": {
            "REVISION": ctx.build.commit,
            "VERSION": "daily",
            "EDITION": "rolling",
            "STRING": ctx.build.commit[:8],
        },
        "auto_tag": False,
        "tag": "daily",
        "pull_image": False,
        "http_proxy": {
            "from_secret": "ci_http_proxy",
        },
        "https_proxy": {
            "from_secret": "ci_http_proxy",
        },
    }
    return [{
        "name": "container-build-daily",
        "steps": makeNodeGenerate("") +
                 makeGoGenerate("") + [
            {
                "name": "dryrun",
                "image": PLUGINS_DOCKER_BUILDX,
                # without secrets, a pull request has none
                "settings": dict(build, dry_run = True, platforms = "linux/amd64", repo = "opencloud"),
                "when": [event["pull_request"]],
            },
            {
                "name": "build-and-push",
                "image": PLUGINS_DOCKER_BUILDX,
                "settings": dict(build, platforms = "linux/amd64,linux/arm64", repo = image["repo"], logins = image["logins"]),
                "when": [event["base"]],
            },
        ],
        "depends_on": getPipelineNames(getGoBinForTesting(ctx)),
        "when": [
            event["base"],
            {
                "event": "pull_request",
                "path": {
                    "exclude": skipIfUnchanged(ctx, "build-docker"),
                },
            },
        ],
    }]

def checkVersionPlaceholder():
    return [{
        "name": "check-version-placeholder",
        "steps": [
            {
                "name": "check-version-placeholder-next",
                "image": OC_CI_ALPINE,
                "commands": [
                    "grep -r -e '%%NEXT%%' %s/services %s/pkg > next_version.txt || true" % (
                        dirs["base"],
                        dirs["base"],
                    ),
                    'if [ -s next_version.txt ]; then echo "replace version placeholders"; cat next_version.txt; exit 1; fi',
                ],
                "when": [
                    {
                        "event": "pull_request",
                    },
                ],
            },
            {
                "name": "check-version-placeholder-next-production-release",
                "image": OC_CI_ALPINE,
                "commands": [
                    "grep -r -e '%%NEXT_PRODUCTION_VERSION%%' %s/services %s/pkg > next_production_version.txt || true" % (
                        dirs["base"],
                        dirs["base"],
                    ),
                    'if [ -s next_production_version.txt ]; then echo "replace version placeholders"; cat next_production_version.txt; exit 1; fi',
                ],
                "when": [
                    {
                        "event": "pull_request",
                        "evaluate": 'CI_COMMIT_PULL_REQUEST_LABELS contains "production_release"',
                    },
                ],
            },
        ],
    }]

def dockerRelease(ctx, repo, build_type):
    build_args = {
        "REVISION": "%s" % ctx.build.commit,
        "VERSION": "%s" % (ctx.build.ref.replace("refs/tags/", "") if ctx.build.event == "tag" else "daily"),
        "EDITION": "stable" if build_type == "production" else "rolling",
    }

    if ctx.build.event != "tag":
        build_args["STRING"] = ctx.build.commit[:8]

    # if no additional tag is given, the build-plugin adds latest
    hard_tag = "daily"
    if ctx.build.event == "tag":
        tag_version = ctx.build.ref.replace("refs/tags/v", "")
        tag_parts = tag_version.split("-")

        # if a tag has something appended with "-" i.e. alpha, beta, rc1...
        # set the entire string as tag, else tag with latest (same as empty with current plugin)
        hard_tag = tag_version if len(tag_parts) > 1 else "latest"

    depends_on = getPipelineNames(getGoBinForTesting(ctx))

    if ctx.build.event == "tag":
        depends_on = []

    return {
        "name": "container-build-%s" % build_type,
        "steps": makeNodeGenerate("") +
                 makeGoGenerate("") + [
            {
                "name": "dryrun",
                "image": PLUGINS_DOCKER_BUILDX,
                "settings": {
                    "context": ".",
                    "dry_run": True,
                    "platforms": "linux/amd64",  # do dry run only on the native platform
                    "repo": "%s,quay.io/%s,registry.heinlein.group/%s" % (repo, repo, repo),
                    "auto_tag": False if build_type == "daily" else True,
                    "tag": hard_tag,
                    "default_tag": "daily",
                    "dockerfile": "opencloud/docker/Dockerfile.multiarch",
                    "build_args": build_args,
                    "pull_image": False,
                    "http_proxy": {
                        "from_secret": "ci_http_proxy",
                    },
                    "https_proxy": {
                        "from_secret": "ci_http_proxy",
                    },
                },
                "when": [event["pull_request"]],
            },
            {
                "name": "build-and-push",
                "image": PLUGINS_DOCKER_BUILDX,
                "settings": {
                    "context": ".",
                    "repo": "%s,quay.io/%s,registry.heinlein.group/%s" % (repo, repo, repo),
                    "platforms": "linux/amd64,linux/arm64",  # we can add remote builders
                    "auto_tag": False if build_type == "daily" else True,
                    "tag": hard_tag,
                    "default_tag": "daily",
                    "dockerfile": "opencloud/docker/Dockerfile.multiarch",
                    "build_args": build_args,
                    "pull_image": False,
                    "http_proxy": {
                        "from_secret": "ci_http_proxy",
                    },
                    "https_proxy": {
                        "from_secret": "ci_http_proxy",
                    },
                    "logins": [
                        {
                            "registry": "https://index.docker.io/v1/",
                            "username": {
                                "from_secret": "docker_username",
                            },
                            "password": {
                                "from_secret": "docker_password",
                            },
                        },
                        {
                            "registry": "https://quay.io",
                            "username": {
                                "from_secret": "quay_username",
                            },
                            "password": {
                                "from_secret": "quay_password",
                            },
                        },
                        {
                            "registry": "https://registry.heinlein.group",
                            "username": {
                                "from_secret": "harbor_opencloudeu_user",
                            },
                            "password": {
                                "from_secret": "harbor_opencloudeu_password",
                            },
                        },
                    ],
                },
                "when": [
                    event["cron"],
                    event["base"],
                    event["tag"],
                ],
            },
            {
                "name": "notation-signing",
                "image": PLUGINS_NOTATION,
                "settings": {
                    "key": {
                        "from_secret": "notation_key",
                    },
                    "crt": {
                        "from_secret": "notation_cert",
                    },
                    "target": "registry.heinlein.group/%s:%s" % (repo, hard_tag),
                    "pull_image": True,
                    "logins": [
                        {
                            "registry": "https://registry.heinlein.group",
                            "username": {
                                "from_secret": "harbor_opencloudeu_user",
                            },
                            "password": {
                                "from_secret": "harbor_opencloudeu_password",
                            },
                        },
                    ],
                },
                "when": [
                    event["cron"],
                    event["base"],
                    event["tag"],
                ],
            },
        ],
        "depends_on": depends_on,
        "when": [
            event["cron"],
            event["base"],
            {
                "event": "pull_request",
                "path": {
                    "exclude": skipIfUnchanged(ctx, "build-docker"),
                },
            },
            event["tag"],
        ],
    }

def binaryReleases(ctx):
    pipelines = []
    depends_on = getPipelineNames(getGoBinForTesting(ctx))

    for os in config["binaryReleases"]["os"]:
        pipelines.append(binaryRelease(ctx, os, depends_on))

    return pipelines

def binaryRelease(ctx, arch, depends_on = []):
    return {
        "name": "binaries-%s" % arch,
        "steps": makeNodeGenerate("") +
                 makeGoGenerate("") + [
            {
                "name": "build",
                "image": OC_CI_GOLANG,
                "environment": {
                    "VERSION": (ctx.build.ref.replace("refs/tags/", "") if ctx.build.event == "tag" else "daily"),
                    "EDITION": "rolling",
                    "HTTP_PROXY": {
                        "from_secret": "ci_http_proxy",
                    },
                    "HTTPS_PROXY": {
                        "from_secret": "ci_http_proxy",
                    },
                },
                "commands": [
                    "make -C opencloud release-%s" % arch,
                ],
            },
            {
                "name": "finish",
                "image": OC_CI_GOLANG,
                "environment": CI_HTTP_PROXY_ENV,
                "commands": [
                    "make -C opencloud release-finish",
                ],
                "when": [
                    event["cron"],
                    event["base"],
                    event["tag"],
                ],
            },
            {
                "name": "release",
                "image": PLUGINS_GITHUB_RELEASE,
                "settings": {
                    "api_key": {
                        "from_secret": "github_token",
                    },
                    "files": [
                        "opencloud/dist/release/*",
                    ],
                    "title": ctx.build.ref.replace("refs/tags/v", ""),
                    "prerelease": len(ctx.build.ref.split("-")) > 1,
                },
                "when": [
                    event["tag"],
                ],
            },
        ],
        "depends_on": depends_on,
        "when": [
            event["cron"],
            event["base"],
            {
                "event": "pull_request",
                "path": {
                    "exclude": skipIfUnchanged(ctx, "build-binary"),
                },
            },
            event["tag"],
        ],
    }

def licenseCheck(ctx):
    return [{
        "name": "check-licenses",
        "steps": restoreGoBinCache() + [
            {
                "name": "node-check-licenses",
                "image": OC_CI_NODEJS_ALPINE,
                "commands": [
                    "make ci-node-check-licenses",
                ],
            },
            {
                "name": "node-save-licenses",
                "image": OC_CI_NODEJS_ALPINE,
                "commands": [
                    "make ci-node-save-licenses",
                ],
            },
            {
                "name": "go-check-licenses",
                "image": OC_CI_GOLANG,
                "environment": CI_HTTP_PROXY_ENV,
                "commands": [
                    "make ci-go-check-licenses",
                ],
            },
            {
                "name": "go-save-licenses",
                "image": OC_CI_GOLANG,
                "environment": CI_HTTP_PROXY_ENV,
                "commands": [
                    "make ci-go-save-licenses",
                ],
            },
            {
                "name": "tarball",
                "image": OC_CI_ALPINE,
                "commands": [
                    "cd third-party-licenses && tar -czf ../third-party-licenses.tar.gz *",
                ],
            },
        ] + ([{
            "name": "release",
            "image": PLUGINS_GITHUB_RELEASE,
            "settings": {
                "api_key": {
                    "from_secret": "github_token",
                },
                "files": [
                    "third-party-licenses.tar.gz",
                ],
                "title": ctx.build.ref.replace("refs/tags/v", ""),
                "prerelease": len(ctx.build.ref.split("-")) > 1,
            },
            "when": [
                event["tag"],
            ],
        }] if profile(ctx)["releases"] else []),
        "when": [
            event["base"],
            event["pull_request"],
            event["tag"],
        ],
        "workspace": workspace,
    }]

def readyReleaseGo():
    return [{
        "name": "ready-release-go",
        "steps": [
            {
                "name": "release-helper",
                "image": READY_RELEASE_GO,
                "settings": {
                    "git_email": "devops@opencloud.eu",
                    "forge_type": "github",
                    "forge_token": {
                        "from_secret": "github_token",
                    },
                },
            },
        ],
        "when": [event["base"]],
    }]

def releaseDockerReadme(repo, build_type):
    return {
        "name": "readme-%s" % build_type,
        "steps": [
            {
                "name": "push-docker",
                "image": CHKO_DOCKER_PUSHRM,
                "environment": {
                    "DOCKER_USER": {
                        "from_secret": "docker_username",
                    },
                    "DOCKER_PASS": {
                        "from_secret": "docker_password",
                    },
                    "PUSHRM_TARGET": repo,
                    "PUSHRM_SHORT": "Docker images for %s" % repo,
                    "PUSHRM_FILE": "README.md",
                },
            },
            {
                "name": "push-quay",
                "image": CHKO_DOCKER_PUSHRM,
                "environment": {
                    "APIKEY__QUAY_IO": {
                        "from_secret": "quay_apikey",
                    },
                    "PUSHRM_TARGET": "quay.io/%s" % repo,
                    "PUSHRM_FILE": "README.md",
                    "PUSHRM_PROVIDER": "quay",
                },
            },
        ],
        "when": [
            event["cron"],
            event["base"],
            event["tag"],
        ],
    }

def makeNodeGenerate(module):
    if module == "":
        make = "make"
    else:
        make = "make -C %s" % module
    return [
        {
            "name": "generate nodejs",
            "image": OC_CI_NODEJS,
            "environment": {
                "CHROMEDRIVER_SKIP_DOWNLOAD": True,  # install fails on arm and chromedriver is a test only dependency
            },
            "commands": [
                "pnpm config set store-dir ./.pnpm-store",
                "for i in $(seq 3); do %s node-generate-prod && break || sleep 1; done" % make,
            ],
        },
    ]

def makeGoGenerate(module):
    if module == "":
        make = "make"
    else:
        make = "make -C %s" % module
    return [
        {
            "name": "generate go",
            "image": OC_CI_GOLANG,
            "commands": [
                "for i in $(seq 3); do %s go-generate && break || sleep 1; done" % make,
            ],
            "environment": CI_HTTP_PROXY_ENV,
        },
    ]

def genDocsPr(ctx):
    return [{
        "name": "gen-docs-pr",
        "skip_clone": True,
        "workspace": {
            "base": "/woodpecker",
            "path": "docs_gen_pr",
        },
        "steps": [
            {
                "name": "make-docs-pr",
                "image": OC_CI_GOLANG,
                "pull": True,
                "environment": {
                    "GH_TOKEN": {
                        "from_secret": "github_token",
                    },
                    "CI_SSH_KEY": {
                        "from_secret": "markdown-docs-generator-push-key",
                    },
                    "CI_SSH_KEY_DOCS": {
                        "from_secret": "gh-docs-push-key",
                    },
                    "GIT_SSH_COMMAND": "ssh -o StrictHostKeyChecking=no -i /root/id_rsa",
                    "OC_GIT_BRANCH": "${CI_COMMIT_BRANCH}",
                    "MY_TARGET_BRANCH": "${CI_COMMIT_BRANCH##stable-}",
                },
                "commands": [
                    'export DOC_GIT_TARGET_FOLDER="$$(if [ \"$$MY_TARGET_BRANCH\" = \"main\" ]; then echo \"tmpdocs/docs/_static/env-vars/\"; else echo \"tmpdocs/versioned_docs/version-$${MY_TARGET_BRANCH}/_static/env-vars/\"; fi)"',
                    'echo "$${CI_SSH_KEY}" > /root/id_rsa && chmod 600 /root/id_rsa',
                    'git config --global user.email "devops@opencloud.eu"',
                    'git config --global user.name "openclouders"',
                    "git clone git@github.com:opencloud-eu/markdown-docs-generator.git /woodpecker/docs_gen_pr",
                    'echo "$${CI_SSH_KEY_DOCS}" > /root/id_rsa && chmod 600 /root/id_rsa',
                    "make git-clone",
                    "make all",
                    "make create-docs-pullrequest",
                ],
            },
        ],
        "when": [
            {
                "event": "push",
                "path": {
                    "include": [
                        "services/*/pkg/config/**/*.go",
                        "pkg/**/*.go",
                    ],
                },
                "branch": "[main, stable-*]",
            },
            {
                "event": "cron",
                "branch": "main",
                "cron": "nightly*",
            },
        ],
    }]

def serverTestingDocs(ctx):
    return [{
        "name": "server-testing-docs",
        "steps": [
            {
                "name": "build",
                "image": OC_CI_NODEJS,
                "commands": [
                    "node tests/scripts/generate-docs.mjs",
                    # add dummy woodpecker config to disable CI on push to the docs branch
                    "printf 'def main(ctx):\n    return [{\n        \"name\":\"dummy-pipeline\",\n" +
                    "        \"steps\":[{\"name\":\"dummy-step\",\"image\":\"alpine:latest\"}],\n" +
                    "        \"when\":[{\"branch\":[\"main\"]}],\n    }]\n' > tests/.docs-dist/.woodpecker.star",
                ],
            },
            {
                "name": "publish",
                "image": "plugins/gh-pages:1",
                "settings": {
                    "username": {
                        "from_secret": "github_username",
                    },
                    "password": {
                        "from_secret": "github_token",
                    },
                    "pages_directory": "tests/.docs-dist/",
                    "copy_contents": True,
                    "target_branch": "server-testing-docs",
                    "delete": True,
                },
                "when": [
                    {
                        "event": ["push"],
                        "branch": "${CI_REPO_DEFAULT_BRANCH}",
                    },
                ],
            },
        ],
        "when": [
            {
                "event": ["push", "pull_request"],
                "path": "tests/README.md",
            },
        ],
    }]

def notifyMatrixCheckSteps(ctx, depends_on):
    if not profile(ctx)["notifications"]:
        return []
    result = [{
        "name": "all-checks-finished",
        "skip_clone": True,
        "depends_on": depends_on,
        "steps": [
            {
                "name": "notify-matrix",
                "image": OC_CI_GOLANG,
                "environment": {
                    "HTTP_PROXY": {
                        "from_secret": "ci_http_proxy",
                    },
                    "HTTPS_PROXY": {
                        "from_secret": "ci_http_proxy",
                    },
                    "MATRIX_HOME_SERVER": "matrix.org",
                    "MATRIX_ROOM_ALIAS": {
                        "from_secret": "opencloud-notifications-channel",
                    },
                    "MATRIX_USER": {
                        "from_secret": "opencloud-notifications-user",
                    },
                    "MATRIX_PASSWORD": {
                        "from_secret": "opencloud-notifications-user-password",
                    },
                    "QA_REPO": "https://github.com/opencloud-eu/qa.git",
                    "QA_REPO_BRANCH": "main",
                    "CI_WOODPECKER_URL": {
                        "from_secret": "oc_ci_url",
                    },
                    "CI_WOODPECKER_TOKEN": profile(ctx)["woodpeckerToken"],
                },
                "commands": [
                    # the ID of the repository in Woodpecker, from e.g. https://ci.example.com/repos/3/pipeline/1234
                    "export CI_REPO_ID=$(printf '%s' \"$CI_PIPELINE_URL\" | sed 's|.*/repos/\\([0-9]*\\)/.*|\\1|')",
                    "git clone --single-branch --branch $QA_REPO_BRANCH $QA_REPO /tmp/qa",
                    "cd /tmp/qa/scripts/matrix-notification/",
                    "go run matrix-notification.go",
                ],
            },
        ],
        "when": [
            dict(event["cron"], status = ["success", "failure"]),
            dict(event["base"], status = ["success", "failure"]),
            dict(event["pull_request"], status = ["success", "failure"]),
        ],
    }]

    return result

def opencloudServer(storage = "decomposed", depends_on = [], deploy_type = "", extra_server_environment = {}, with_wrapper = False, tika_enabled = False, watch_fs_enabled = False):
    container_name = OC_SERVER_NAME
    environment = {
        "OC_URL": OC_URL,
        "OC_BASE_DATA_PATH": "%s/.opencloud" % OC_SERVER_HOME,  # the api tests get the same path
        "OC_CONFIG_DIR": "%s/.opencloud/config" % OC_SERVER_HOME,  # needed for checking config later
        "STORAGE_USERS_DRIVER": "%s" % storage,
        "PROXY_ENABLE_BASIC_AUTH": True,
        "WEB_UI_CONFIG_FILE": "%s/%s" % (dirs["base"], dirs["opencloudConfig"]),
        "OC_LOG_LEVEL": "error",
        "IDM_CREATE_DEMO_USERS": True,  # needed for litmus and cs3api-validator tests
        "IDM_ADMIN_PASSWORD": "admin",  # override the random admin password from `opencloud init`
        "FRONTEND_SEARCH_MIN_LENGTH": "2",
        "OC_ASYNC_UPLOADS": True,
        "OC_EVENTS_ENABLE_TLS": False,
        "NATS_NATS_HOST": "0.0.0.0",
        "NATS_NATS_PORT": 9233,
        "OC_JWT_SECRET": "some-opencloud-jwt-secret",
        "EVENTHISTORY_STORE": "memory",
        "OC_TRANSLATION_PATH": "%s/tests/config/translations" % dirs["base"],
        "ACTIVITYLOG_WRITE_BUFFER_DURATION": "0",  # Disable write buffer so that test expectations are met in time
        "OC_LDAP_LOOKUP_CACHE_TTL": "0",  # disable ldap lookup cache so that test fixture change are applied right away
        "OC_ENABLE_GUEST_LINKS": True,
        # search grpc port needed for index cli tests
        "SEARCH_GRPC_ADDR": "0.0.0.0:9220",
        # debug addresses required for running services health tests
        "ACTIVITYLOG_DEBUG_ADDR": "0.0.0.0:9197",
        "APP_PROVIDER_DEBUG_ADDR": "0.0.0.0:9165",
        "APP_REGISTRY_DEBUG_ADDR": "0.0.0.0:9243",
        "AUTH_BASIC_DEBUG_ADDR": "0.0.0.0:9147",
        "AUTH_MACHINE_DEBUG_ADDR": "0.0.0.0:9167",
        "AUTH_SERVICE_DEBUG_ADDR": "0.0.0.0:9198",
        "CLIENTLOG_DEBUG_ADDR": "0.0.0.0:9260",
        "EVENTHISTORY_DEBUG_ADDR": "0.0.0.0:9270",
        "FRONTEND_DEBUG_ADDR": "0.0.0.0:9141",
        "GATEWAY_DEBUG_ADDR": "0.0.0.0:9143",
        "GRAPH_DEBUG_ADDR": "0.0.0.0:9124",
        "GROUPS_DEBUG_ADDR": "0.0.0.0:9161",
        "IDM_DEBUG_ADDR": "0.0.0.0:9239",
        "IDP_DEBUG_ADDR": "0.0.0.0:9134",
        "INVITATIONS_DEBUG_ADDR": "0.0.0.0:9269",
        "NATS_DEBUG_ADDR": "0.0.0.0:9234",
        "OCM_DEBUG_ADDR": "0.0.0.0:9281",
        "OCS_DEBUG_ADDR": "0.0.0.0:9114",
        "POSTPROCESSING_DEBUG_ADDR": "0.0.0.0:9255",
        "PROXY_DEBUG_ADDR": "0.0.0.0:9205",
        "SEARCH_DEBUG_ADDR": "0.0.0.0:9224",
        "SETTINGS_DEBUG_ADDR": "0.0.0.0:9194",
        "SHARING_DEBUG_ADDR": "0.0.0.0:9151",
        # the ocwrapper restarts the server mid-migration and leaves a stale migration lock behind
        "SHARING_USER_JSONCS3_SKIP_MIGRATIONS": True,
        "SSE_DEBUG_ADDR": "0.0.0.0:9139",
        "STORAGE_PUBLICLINK_DEBUG_ADDR": "0.0.0.0:9179",
        "STORAGE_SHARES_DEBUG_ADDR": "0.0.0.0:9156",
        "STORAGE_SYSTEM_DEBUG_ADDR": "0.0.0.0:9217",
        "STORAGE_USERS_DEBUG_ADDR": "0.0.0.0:9159",
        "THUMBNAILS_DEBUG_ADDR": "0.0.0.0:9189",
        "USERLOG_DEBUG_ADDR": "0.0.0.0:9214",
        "USERS_DEBUG_ADDR": "0.0.0.0:9145",
        "WEB_DEBUG_ADDR": "0.0.0.0:9104",
        "WEBDAV_DEBUG_ADDR": "0.0.0.0:9119",
        "WEBFINGER_DEBUG_ADDR": "0.0.0.0:9279",
        "STORAGE_USERS_POSIX_SCAN_DEBOUNCE_DELAY": 0,
        "OC_MACHINE_AUTH_API_KEY": MACHINE_AUTH_API_KEY,
    }

    if storage == "posix":
        environment["STORAGE_USERS_ID_CACHE_STORE"] = "nats-js-kv"

    if storage == "decomposeds3":
        environment.update(decomposedS3Environment())

    if deploy_type == "":
        environment["FRONTEND_OCS_ENABLE_DENIALS"] = True

        # fonts map for txt thumbnails (including unicode support)
        environment["THUMBNAILS_TXT_FONTMAP_FILE"] = "%s/tests/config/woodpecker/fontsMap.json" % (dirs["base"])

    if deploy_type == "cs3api_validator":
        environment["GATEWAY_GRPC_ADDR"] = "0.0.0.0:9142"  #  make gateway available to cs3api-validator
        environment["STORAGE_USERS_HTTP_ADDR"] = "0.0.0.0:9158"  # make dataprovider available to wopi server
        environment["STORAGE_USERS_DATA_SERVER_URL"] = "http://opencloud-server:9158/data"  # make dataprovider routable by wopi server
        environment["OC_SHARING_PUBLIC_SHARE_MUST_HAVE_PASSWORD"] = False

    if deploy_type == "wopi_validator":
        environment["GATEWAY_GRPC_ADDR"] = "0.0.0.0:9142"  # make gateway available to wopi server
        environment["STORAGE_USERS_HTTP_ADDR"] = "0.0.0.0:9158"  # make dataprovider available to wopi server
        environment["STORAGE_USERS_DATA_SERVER_URL"] = "http://opencloud-server:9158/data"  # make dataprovider routable by wopi server
        environment["APP_PROVIDER_EXTERNAL_ADDR"] = "eu.opencloud.api.app-provider"
        environment["APP_PROVIDER_DRIVER"] = "wopi"
        environment["APP_PROVIDER_WOPI_APP_NAME"] = "FakeOffice"
        environment["APP_PROVIDER_WOPI_APP_URL"] = "http://fakeoffice:8080"
        environment["APP_PROVIDER_WOPI_INSECURE"] = True
        environment["APP_PROVIDER_WOPI_WOPI_SERVER_EXTERNAL_URL"] = "http://wopi-fakeoffice:9300"
        environment["APP_PROVIDER_WOPI_FOLDER_URL_BASE_URL"] = OC_URL

    if deploy_type == "federation":
        environment["OC_URL"] = OC_FED_URL
        environment["PROXY_HTTP_ADDR"] = OC_FED_DOMAIN
        container_name = FED_OC_SERVER_NAME

    if tika_enabled:
        environment["FRONTEND_FULL_TEXT_SEARCH_ENABLED"] = True
        environment["SEARCH_EXTRACTOR_TYPE"] = "tika"
        environment["SEARCH_EXTRACTOR_TIKA_TIKA_URL"] = "http://tika:9998"
        environment["SEARCH_EXTRACTOR_TIKA_CLEAN_STOP_WORDS"] = True
        environment["SEARCH_EXTRACTOR_CS3SOURCE_INSECURE"] = True

    if watch_fs_enabled:
        environment["STORAGE_USERS_POSIX_WATCH_FS"] = True

    for item in extra_server_environment:
        environment[item] = extra_server_environment[item]

    # Run the server as a regular user, as OpenCloud runs in production (uid 1000 in its
    # container image): root bypasses file permissions, so the tests can't catch code
    # that depends on them. The ocwrapper runs as that user too, so the files that the
    # tests create in the storage through it belong to the server's user.
    root_commands = [
        "adduser -D -u 1000 -h %s %s" % (OC_SERVER_HOME, OC_SERVER_USER),
    ]
    server_commands = [
        "%s init --insecure true" % dirs["opencloudBin"],
        "cat $OC_CONFIG_DIR/opencloud.yaml",
        "cp tests/config/woodpecker/app-registry.yaml $OC_CONFIG_DIR/app-registry.yaml",
        "env | sort",
    ]
    if with_wrapper:
        root_commands.append(
            "make -C %s build" % dirs["ocWrapper"],
        )
        server_commands.append(
            "%s/bin/ocwrapper serve --bin %s --url %s --admin-username admin --admin-password admin" % (dirs["ocWrapper"], dirs["opencloudBin"], environment["OC_URL"]),
        )
    else:
        server_commands.append(
            "%s server" % dirs["opencloudBin"],
        )

    wait_for_opencloud = {
        "name": "wait-for-%s" % container_name,
        "image": OC_CI_ALPINE,
        "commands": [
            # wait for opencloud-server to be ready (5 minutes)
            "timeout 300 bash -c 'while [ $(curl -sk -uadmin:admin " +
            "%s/graph/v1.0/users/admin " % environment["OC_URL"] +
            "-w %{http_code} -o /dev/null) != 200 ]; do sleep 1; done'",
        ],
    }

    opencloud_server = {
        "name": container_name,
        "image": OC_CI_GOLANG,
        "detach": True,
        "environment": environment,
        "commands": root_commands + [
            "su %s -c %s" % (OC_SERVER_USER, shell_quote(" && ".join(server_commands))),
        ],
    }

    steps = [
        opencloud_server,
        wait_for_opencloud,
    ]

    # empty depends_on list makes steps to run in parallel, what we don't want
    if depends_on:
        steps[0]["depends_on"] = depends_on
        steps[1]["depends_on"] = depends_on

    return steps

def shell_quote(s):
    """
    Quotes a string as one word for the POSIX shell.

    Args:
        s (str): The string to quote.

    Returns:
        str: The string in single quotes, each single quote in it as '"'"'.
    """
    return "'%s'" % s.replace("'", "'\"'\"'")

def startOpenCloudService(service = None, name = None, environment = {}):
    """
    Starts an OpenCloud service in a detached container.

    Args:
        service (str): The name of the service to start.
        name (str): The name of the container.
        environment (dict): The environment variables to set in the container.

    Returns:
        list: A list of pipeline steps to start the service.
    """

    if not service:
        return []
    if not name:
        name = service

    return [
        {
            "name": name,
            "image": OC_CI_GOLANG,
            "detach": True,
            "environment": environment,
            "commands": [
                "%s %s server" % (dirs["opencloudBin"], service),
            ],
        },
    ]

def redis():
    return [
        {
            "name": "redis",
            "image": REDIS,
        },
    ]

def redisForOCStorage(storage = "decomposed"):
    if storage == "owncloud":
        return redis()
    else:
        return

def cephService():
    # a Ceph with an S3 endpoint (the RADOS gateway) on port 8080, for the decomposeds3
    # storage driver
    return [{
        "name": "ceph",
        "image": CEPH_DAEMON,
        "environment": {
            "CEPH_DAEMON": "demo",
            "NETWORK_AUTO_DETECT": "4",
            "MON_IP": "0.0.0.0",
            "CEPH_PUBLIC_NETWORK": "0.0.0.0/0",
            "RGW_CIVETWEB_PORT": "4000",
            "RGW_NAME": "ceph",
            "CEPH_DEMO_UID": "test-user",
            "CEPH_DEMO_ACCESS_KEY": "test",
            "CEPH_DEMO_SECRET_KEY": "test",
            "CEPH_DEMO_BUCKET": "test",
        },
    }]

def build():
    return [
        {
            "name": "build",
            "image": OC_CI_GOLANG,
            "commands": [
                "for i in $(seq 3); do make -C opencloud build && break || sleep 1; done",
            ],
            "environment": CI_HTTP_PROXY_ENV,
        },
    ]

def skipIfUnchanged(ctx, type):
    if "full-ci" in ctx.build.title.lower() or ctx.build.event == "tag" or ctx.build.event == "cron":
        return []

    base = [
        ".agents/**",
        ".claude/**",
        ".github/**",
        ".vscode/**",
        "docs/**",
        "deployments/**",
        ".codacy.yml",
        "CHANGELOG.md",
        "CONTRIBUTING.md",
        "LICENSE",
        "README.md",
        "release-config.ts",
    ]
    unit = [
        "**/*_test.go",
    ]
    acceptance = [
        "tests/acceptance/**",
    ]

    skip = []
    if type == "acceptance-tests" or type == "e2e-tests" or type == "lint":
        skip = base + unit
    elif type == "unit-tests":
        skip = base + acceptance
    elif type == "build-binary" or type == "build-docker" or type == "litmus":
        skip = base + unit + acceptance
    elif type == "cache" or type == "base":
        skip = base

    return skip

def translation_sync(ctx):
    return [{
        "name": "translation-sync",
        "steps": [
            {
                "name": "translation-update",
                "image": OC_CI_GOLANG,
                "commands": [
                    "make l10n-read",
                    "mkdir tx && cd tx",
                    "curl -o- https://raw.githubusercontent.com/transifex/cli/master/install.sh | bash",
                    "export PATH=$PATH:$(pwd) && cd ..",
                    "make l10n-push",
                    "make l10n-pull",
                    "rm -rf tx",
                    "make l10n-clean",
                ],
                "environment": {
                    "TX_TOKEN": {
                        "from_secret": "tx_token",
                    },
                },
            },
            {
                "name": "translation-push",
                "image": PLUGINS_GIT_ACTION,
                "settings": {
                    "action": ["commit", "push"],
                    "branch": ctx.build.branch,
                    "message": "[tx] updated from transifex",
                    "author_name": "opencloudeu",
                    "author_email": "devops@opencloud.eu",
                    "netrc_username": {
                        "from_secret": "github_username",
                    },
                    "netrc_password": {
                        "from_secret": "github_token",
                    },
                    "empty_commit": False,
                },
            },
        ],
        "when": [
            event["translation_sync"],
        ],
    }]

def checkStarlark(ctx):
    return [{
        "name": "check-starlark",
        "steps": [
            {
                "name": "format-check-starlark",
                "image": OC_CI_BAZEL_BUILDIFIER,
                "commands": [
                    "buildifier --mode=check .woodpecker.star",
                ],
            },
            {
                "name": "show-diff",
                "image": OC_CI_BAZEL_BUILDIFIER,
                "commands": [
                    "buildifier --mode=fix .woodpecker.star",
                    "git diff",
                ],
                "when": [
                    {
                        "status": "failure",
                    },
                ],
            },
        ],
        "depends_on": [],
        "when": [
            event["cron"],
            event["base"],
            {
                "event": "pull_request",
                "path": {
                    "exclude": skipIfUnchanged(ctx, "base"),
                },
            },
        ],
    }]

def genericCache(name, action, mounts, cache_path):
    rebuild = False
    restore = False
    if action == "rebuild":
        rebuild = True
        action = "rebuild"
    else:
        restore = True
        action = "restore"

    step = {
        "name": "%s_%s" % (action, name),
        "image": PLUGINS_S3_CACHE,
        "settings": {
            "endpoint": CACHE_S3_SERVER,
            "rebuild": rebuild,
            "restore": restore,
            "mount": mounts,
            "access_key": {
                "from_secret": "cache_s3_access_key",
            },
            "secret_key": {
                "from_secret": "cache_s3_secret_key",
            },
            "filename": "%s.tar" % name,
            "path": cache_path,
            "fallback_path": cache_path,
        },
    }
    return step

PURGE_TARGETS = [
    # short lived build artifacts (binaries, s3-cache)
    ("cache", 1),
    # reusable build caches and debug artifacts (reports, traces, logs)
    ("dev", 14),
    ("public", 14),
]

def purgeS3Cache():
    commands = ["mc alias set s3 $MC_HOST $AWS_ACCESS_KEY_ID $AWS_SECRET_ACCESS_KEY"]
    for bucket, flush_age in PURGE_TARGETS:
        commands.append("to_delete=$(mc find s3/%s/ --older-than %sd || true)" % (bucket, flush_age))
        commands.append('if [ -n "$to_delete" ]; then mc rm $to_delete; fi')

    return {
        "name": "purge_ci_cache",
        "skip_clone": True,
        "when": [
            event["purge_cache"],
        ],
        "steps": [
            {
                "name": "purge",
                "image": MINIO_MC,
                "environment": MINIO_MC_ENV,
                "commands": commands,
            },
        ],
    }

def genericBuildArtifactCache(ctx, name, action, path):
    if action == "rebuild" or action == "restore":
        cache_path = "%s/%s/%s" % ("cache", repo_slug, ctx.build.commit + "-${CI_PIPELINE_NUMBER}")
        name = "%s_build_artifact_cache" % name
        return genericCache(name, action, [path], cache_path)

    return []

def restoreBuildArtifactCache(ctx, name, path):
    return [genericBuildArtifactCache(ctx, name, "restore", path)]

def rebuildBuildArtifactCache(ctx, name, path):
    return [genericBuildArtifactCache(ctx, name, "rebuild", path)]

def pipelineSanityChecks(pipelines):
    """pipelineSanityChecks helps the CI developers to find errors before running it

    These sanity checks are only executed on when converting starlark to yaml.
    Error outputs are only visible when the conversion is done with the woodpecker cli.

    Args:
      pipelines: pipelines to be checked, normally you should run this on the return value of main()

    Returns:
      none
    """

    # check if name length of pipeline and steps are exceeded.
    max_name_length = 50
    for pipeline in pipelines:
        pipeline_name = pipeline["name"]
        if len(pipeline_name) > max_name_length:
            print("Error: pipeline name %s is longer than 50 characters" % pipeline_name)

        for step in pipeline["steps"]:
            step_name = step["name"]
            if len(step_name) > max_name_length:
                print("Error: step name %s in pipeline %s is longer than 50 characters" % (step_name, pipeline_name))

    # check for non existing depends_on
    possible_depends = []
    for pipeline in pipelines:
        possible_depends.append(pipeline["name"])

    for pipeline in pipelines:
        if "depends_on" in pipeline.keys():
            for depends in pipeline["depends_on"]:
                depends_name = depends["name"] if type(depends) == "dict" else depends
                if not depends_name in possible_depends:
                    print("Error: depends_on %s for pipeline %s is not defined" % (depends_name, pipeline["name"]))

    # check for non declared volumes
    # for pipeline in pipelines:
    #   pipeline_volumes = []
    #   if "workspace" in pipeline.keys():
    #     for volume in pipeline["workspace"]:
    #       pipeline_volumes.append(volume["base"])
    #
    #   for step in pipeline["steps"]:
    #     if "workspace" in step.keys():
    #       for volume in step["workspace"]:
    #         if not volume["base"] in pipeline_volumes:
    #           print("Warning: volume %s for step %s is not defined in pipeline %s" % (volume["base"], step["name"], pipeline["name"]))

    # list used docker images
    print("")
    print("List of used docker images:")

    images = {}

    for pipeline in pipelines:
        for step in pipeline["steps"]:
            image = step["image"]
            if image in images.keys():
                images[image] = images[image] + 1
            else:
                images[image] = 1

    for image in images.keys():
        print(" %sx\t%s" % (images[image], image))

def litmus(ctx, storage):
    if not config["litmus"]:
        return []

    environment = {
        "LITMUS_PASSWORD": "admin",
        "LITMUS_USERNAME": "admin",
        "TESTS": "basic copymove props http",
    }

    litmus_command = "/usr/local/bin/litmus-wrapper"

    pipeline = {
        "name": testPipelineName(storage, "litmus"),
        "steps": evaluateWorkflowStep(ctx) +
                 restoreBuildArtifactCache(ctx, dirs["opencloudBinArtifact"], dirs["opencloudBinPath"]) +
                 waitForStorage(storage) +
                 # litmus does a GET right after a PUT, which fails with 425 Too Early while postprocessing is still running
                 opencloudServer(storage, extra_server_environment = {"OC_ASYNC_UPLOADS": False}) +
                 setupForLitmus() +
                 [
                     {
                         "name": "old-endpoint",
                         "image": OC_LITMUS,
                         "environment": environment,
                         "commands": [
                             "source .env",
                             'export LITMUS_URL="%s/remote.php/webdav"' % OC_URL,
                             litmus_command,
                         ],
                     },
                     {
                         "name": "new-endpoint",
                         "image": OC_LITMUS,
                         "environment": environment,
                         "commands": [
                             "source .env",
                             'export LITMUS_URL="%s/remote.php/dav/files/admin"' % OC_URL,
                             litmus_command,
                         ],
                     },
                     {
                         "name": "new-shared",
                         "image": OC_LITMUS,
                         "environment": environment,
                         "commands": [
                             "source .env",
                             'export LITMUS_URL="%s/remote.php/dav/files/admin/Shares/new_folder/"' % OC_URL,
                             litmus_command,
                         ],
                     },
                     {
                         "name": "old-shared",
                         "image": OC_LITMUS,
                         "environment": environment,
                         "commands": [
                             "source .env",
                             'export LITMUS_URL="%s/remote.php/webdav/Shares/new_folder/"' % OC_URL,
                             litmus_command,
                         ],
                     },
                     #  {
                     #      "name": "public-share",
                     #      "image": OC_LITMUS,
                     #      "environment": {
                     #          "LITMUS_PASSWORD": "admin",
                     #          "LITMUS_USERNAME": "admin",
                     #          "TESTS": "basic copymove http",
                     #      },
                     #      "commands": [
                     #          "source .env",
                     #          "export LITMUS_URL='%s/remote.php/dav/public-files/'$PUBLIC_TOKEN" % OCIS_URL,
                     #          litmus_command,
                     #      ],
                     #  },
                     {
                         "name": "spaces-endpoint",
                         "image": OC_LITMUS,
                         "environment": environment,
                         "commands": [
                             "source .env",
                             "export LITMUS_URL='%s/remote.php/dav/spaces/'$SPACE_ID" % OC_URL,
                             litmus_command,
                         ],
                     },
                 ],
        "services": storageServices(storage) + (redisForOCStorage(storage) or []),
        "depends_on": getPipelineNames(buildOpencloudBinaryForTesting(ctx)),
        "when": [
            event["cron"],
            event["base"],
            {
                "event": "pull_request",
                "path": {
                    "exclude": skipIfUnchanged(ctx, "litmus"),
                },
            },
        ],
    }

    prefixStepCommands(pipeline, [
        ". ./.woodpecker.env",
        '[ "$SKIP_WORKFLOW" = "true" ] && exit 0',
    ])
    return [pipeline]

def setupForLitmus():
    return [{
        "name": "setup-for-litmus",
        "image": OC_CI_NODEJS,
        "environment": {
            "TEST_SERVER_URL": OC_URL,
        },
        "commands": [
            "bash ./tests/config/woodpecker/setup-for-litmus.sh",
            "cat .env",
        ],
    }]

def getWoodpeckerEnvAndCheckScript(ctx):
    path_to_woodpecker_env = "%s/.woodpecker.env" % dirs["base"]
    path_to_check_script = "%s/tests/config/woodpecker/check_web_cache.sh" % dirs["base"]
    return {
        "name": "get-woodpecker-env-and-check-script",
        "image": OC_CI_NODEJS,
        "commands": [
            "cp %s check_web_cache.sh" % path_to_check_script,
        ],
    }

def checkForWebCache(name):
    return {
        "name": "check-for-%s-cache" % name,
        "image": MINIO_MC,
        "environment": MINIO_MC_ENV,
        "commands": [
            "bash -x check_web_cache.sh %s" % name,
        ],
    }

def cloneWeb():
    return {
        "name": "clone-web",
        "image": OC_CI_NODEJS_ALPINE,
        "commands": [
            ". ./.woodpecker.env",
            "if $WEB_CACHE_FOUND; then exit 0; fi",
            "rm -rf %s" % dirs["web"],
            "git clone -b $WEB_BRANCH --single-branch --no-tags https://github.com/opencloud-eu/web.git %s" % dirs["web"],
            "cd %s && git checkout $WEB_COMMITID" % dirs["web"],
        ],
    }

def generateWebPnpmCache(ctx):
    return [
        getWoodpeckerEnvAndCheckScript(ctx),
        checkForWebCache("web-pnpm"),
        cloneWeb(),
        {
            "name": "install-pnpm",
            "image": OC_CI_NODEJS,
            "commands": [
                ". ./.woodpecker.env",
                "if $WEB_CACHE_FOUND; then exit 0; fi",
                "cd %s" % dirs["web"],
                'npm install --silent --global --force "$(jq -r ".packageManager" < package.json)"',
                "pnpm config set store-dir ./.pnpm-store",
                "for i in $(seq 3); do pnpm install && break || sleep 1; done",
            ],
        },
        {
            "name": "zip-pnpm",
            "image": OC_CI_NODEJS,
            "commands": [
                ". ./.woodpecker.env",
                "if $WEB_CACHE_FOUND; then exit 0; fi",
                # zip the pnpm deps before caching
                "if [ ! -d '%s' ]; then mkdir -p %s; fi" % (dirs["zip"], dirs["zip"]),
                "cd %s" % dirs["web"],
                "tar -czf %s .pnpm-store" % dirs["webPnpmZip"],
            ],
        },
        {
            "name": "cache-pnpm",
            "image": MINIO_MC,
            "environment": MINIO_MC_ENV,
            "commands": [
                ". ./.woodpecker.env",
                "if $WEB_CACHE_FOUND; then exit 0; fi",
                # cache using the minio/mc client to the public bucket (long term bucket)
                "mc alias set s3 $MC_HOST $AWS_ACCESS_KEY_ID $AWS_SECRET_ACCESS_KEY",
                "mc cp -r -a %s s3/$CACHE_BUCKET/opencloud/web-test-runner/$WEB_COMMITID" % dirs["webPnpmZip"],
            ],
        },
    ]

def cacheBrowsers(ctx):
    e2e_trigger = [
        event["base"],
        event["cron"],
        {
            "event": "pull_request",
            "path": {
                "exclude": skipIfUnchanged(ctx, "e2e-tests"),
            },
        },
        {
            "event": "tag",
            "ref": "refs/tags/**",
        },
    ]

    check_browser_step = [{
        "name": "check-browsers-cache",
        "image": MINIO_MC,
        "environment": MINIO_MC_ENV,
        "commands": [
            "mc alias set s3 $MC_HOST $AWS_ACCESS_KEY_ID $AWS_SECRET_ACCESS_KEY",
            "mc ls --recursive s3/$CACHE_BUCKET/web",
            "cd %s" % dirs["web"],
            "bash tests/woodpecker/script.sh check_browsers_cache chromium",
        ],
    }]

    webPnpmCacheSteps = restoreWebPnpmCache(extra_commands = [
        "cd %s" % dirs["web"],
        ". ./.woodpecker.env",
        "if $BROWSER_CACHE_FOUND; then exit 0; fi",
        "cd %s" % dirs["base"],
    ])

    browser_cache_steps = [
        {
            "name": "install-browsers",
            "image": OC_CI_NODEJS,
            "commands": [
                "cd %s" % dirs["web"],
                ". ./.woodpecker.env",
                "if $BROWSER_CACHE_FOUND; then exit 0; fi",
                "PLAYWRIGHT_BROWSERS_PATH=/tmp/chromium/.playwright pnpm exec playwright install chromium",
                "tar -czf %s -C /tmp/chromium .playwright" % dirs["chromiumArchive"],
            ],
        },
        {
            "name": "upload-browsers-cache",
            "image": MINIO_MC,
            "environment": MINIO_MC_ENV,
            "commands": [
                "cd %s" % dirs["web"],
                ". ./.woodpecker.env",
                "if $BROWSER_CACHE_FOUND; then exit 0; fi",
                "playwright_version=$(bash tests/woodpecker/script.sh get_playwright_version)",
                "mc alias set s3 $MC_HOST $AWS_ACCESS_KEY_ID $AWS_SECRET_ACCESS_KEY",
                "mc cp -a %s s3/$CACHE_BUCKET/web/browsers-cache/$playwright_version/" % dirs["chromiumArchive"],
                "mc ls --recursive s3/$CACHE_BUCKET/web",
            ],
        },
    ]

    return [{
        "name": "cache-browsers",
        "depends_on": getPipelineNames(buildWebCache(ctx)),
        "steps": restoreWebCache() + check_browser_step + webPnpmCacheSteps + browser_cache_steps,
        "when": e2e_trigger,
    }]

def generateWebCache(ctx):
    return [
        getWoodpeckerEnvAndCheckScript(ctx),
        checkForWebCache("web"),
        cloneWeb(),
        {
            "name": "zip-web",
            "image": OC_CI_NODEJS,
            "commands": [
                ". ./.woodpecker.env",
                "if $WEB_CACHE_FOUND; then exit 0; fi",
                "if [ ! -d '%s' ]; then mkdir -p %s; fi" % (dirs["zip"], dirs["zip"]),
                "tar -czf %s webTestRunner" % dirs["webZip"],
            ],
        },
        {
            "name": "cache-web",
            "image": MINIO_MC,
            "environment": MINIO_MC_ENV,
            "commands": [
                ". ./.woodpecker.env",
                "if $WEB_CACHE_FOUND; then exit 0; fi",
                # cache using the minio/mc client to the 'owncloud' bucket (long term bucket)
                "mc alias set s3 $MC_HOST $AWS_ACCESS_KEY_ID $AWS_SECRET_ACCESS_KEY",
                "mc cp -r -a %s s3/$CACHE_BUCKET/opencloud/web-test-runner/$WEB_COMMITID" % dirs["webZip"],
            ],
        },
    ]

def restoreWebCache():
    return [{
        "name": "restore-web-cache",
        "image": MINIO_MC,
        "environment": MINIO_MC_ENV,
        "commands": [
            "source ./.woodpecker.env",
            "rm -rf %s" % dirs["web"],
            "mkdir -p %s" % dirs["web"],
            "mc alias set s3 $MC_HOST $AWS_ACCESS_KEY_ID $AWS_SECRET_ACCESS_KEY",
            "mc cp -r -a s3/$CACHE_BUCKET/opencloud/web-test-runner/$WEB_COMMITID/web.tar.gz %s" % dirs["zip"],
        ],
    }, {
        "name": "unzip-web-cache",
        "image": OC_CI_NODEJS,
        "commands": [
            "tar -xf %s -C ." % dirs["webZip"],
        ],
    }]

def restoreWebPnpmCache(extra_commands = []):
    return [{
        "name": "restore-web-pnpm-cache",
        "image": MINIO_MC,
        "environment": MINIO_MC_ENV,
        "commands": extra_commands + [
            "source ./.woodpecker.env",
            "mc alias set s3 $MC_HOST $AWS_ACCESS_KEY_ID $AWS_SECRET_ACCESS_KEY",
            "mc cp -r -a s3/$CACHE_BUCKET/opencloud/web-test-runner/$WEB_COMMITID/web-pnpm.tar.gz %s" % dirs["zip"],
        ],
    }, {
        # we need to install again because the node_modules are not cached
        "name": "unzip-and-install-pnpm",
        "image": OC_CI_NODEJS,
        "commands": extra_commands + [
            "cd %s" % dirs["web"],
            "rm -rf .pnpm-store",
            "tar -xf %s" % dirs["webPnpmZip"],
            'npm install --silent --global --force "$(jq -r ".packageManager" < package.json)"',
            "pnpm config set store-dir ./.pnpm-store",
            "for i in $(seq 3); do pnpm install --no-frozen-lockfile && break || sleep 1; done",
        ],
    }]

def restoreBrowsersCache():
    return [{
        "name": "restore-browsers-cache",
        "image": MINIO_MC,
        "environment": MINIO_MC_ENV,
        "commands": [
            "cd %s" % dirs["web"],
            "playwright_version=$(bash tests/woodpecker/script.sh get_playwright_version)",
            "mc alias set s3 $MC_HOST $AWS_ACCESS_KEY_ID $AWS_SECRET_ACCESS_KEY",
            "mc cat s3/$CACHE_BUCKET/web/browsers-cache/$playwright_version/chromium.tar.gz | tar -xzf - -C %s" % dirs["base"],
        ],
    }]

def emailService():
    return [{
        "name": "email",
        "image": AXLLENT_MAILPIT,
    }]

def waitForEmailService():
    return [{
        "name": "wait-for-email",
        "image": OC_CI_WAIT_FOR,
        "commands": [
            "wait-for -host email -port 8025 -timeout 600",
        ],
    }]

def clamavService():
    return [{
        "name": "clamav",
        "image": OC_CI_CLAMAVD,
    }]

def waitForClamavService():
    return [{
        "name": "wait-for-clamav",
        "image": OC_CI_WAIT_FOR,
        "commands": [
            "wait-for -host clamav -port 3310 -timeout 600",
        ],
    }]

def ldapService():
    return [
        {
            "name": "ldap-server",
            "image": OPENLDAP,
            "detach": True,
            "environment": {
                "BITNAMI_DEBUG": "true",
                "LDAP_TLS_VERIFY_CLIENT": "never",
                "LDAP_ENABLE_TLS": "yes",
                "LDAP_TLS_CA_FILE": "/opt/bitnami/openldap/share/openldap.crt",
                "LDAP_TLS_CERT_FILE": "/opt/bitnami/openldap/share/openldap.crt",
                "LDAP_TLS_KEY_FILE": "/opt/bitnami/openldap/share/openldap.key",
                "LDAP_ROOT": "dc=opencloud,dc=eu",
                "LDAP_ADMIN_PASSWORD": "admin",
                "LDAP_CUSTOM_LDIF_DIR": "/tmp/ldif-files",
            },
            "commands": [
                "mkdir -p /opt/bitnami/openldap/share",
                "mkdir -p /tmp/custom-scripts",
                "mkdir -p /tmp/ldif-files",
                "cp tests/config/woodpecker/ldap/*.ldif /tmp/ldif-files/",
                "cp tests/config/woodpecker/ldap/docker-entrypoint-override.sh /tmp/custom-scripts/",
                "chmod +x /tmp/custom-scripts/docker-entrypoint-override.sh",
                "ls -la /tmp/ldif-files/",
                "/tmp/custom-scripts/docker-entrypoint-override.sh /opt/bitnami/scripts/openldap/run.sh",
            ],
            "backend_options": {
                "docker": {
                    "user": "0:0",
                },
            },
        },
    ]

def waitForLdapService():
    return [{
        "name": "wait-for-ldap",
        "image": OC_CI_WAIT_FOR,
        "commands": [
            "wait-for -host ldap-server -port 1636 -timeout 600",
        ],
    }]

def fakeOffice():
    return [
        {
            "name": "fakeoffice",
            "image": OC_CI_ALPINE,
            "environment": {},
            "commands": [
                "sh %s/tests/config/woodpecker/serve-hosting-discovery.sh" % (dirs["base"]),
            ],
        },
    ]

def wopiCollaborationService(name):
    service_name = "wopi-%s" % name

    environment = {
        "MICRO_REGISTRY": "nats-js-kv",
        "MICRO_REGISTRY_ADDRESS": "%s:9233" % OC_SERVER_NAME,
        "COLLABORATION_LOG_LEVEL": "debug",
        "COLLABORATION_GRPC_ADDR": "0.0.0.0:9301",
        "COLLABORATION_HTTP_ADDR": "0.0.0.0:9300",
        "COLLABORATION_DEBUG_ADDR": "0.0.0.0:9304",
        "COLLABORATION_APP_PROOF_DISABLE": True,
        "COLLABORATION_APP_INSECURE": True,
        "COLLABORATION_CS3API_DATAGATEWAY_INSECURE": True,
        "OC_JWT_SECRET": "some-opencloud-jwt-secret",
        "COLLABORATION_WOPI_SECRET": "some-wopi-secret",
        "COLLABORATION_EVENTS_ENDPOINT": "%s:9233" % OC_SERVER_NAME,
        "OC_MACHINE_AUTH_API_KEY": MACHINE_AUTH_API_KEY,
    }

    if name == "collabora":
        environment["COLLABORATION_APP_NAME"] = "Collabora"
        environment["COLLABORATION_APP_PRODUCT"] = "Collabora"
        environment["COLLABORATION_APP_ADDR"] = "https://collabora:9980"
        environment["COLLABORATION_APP_ICON"] = "https://collabora:9980/favicon.ico"
    elif name == "onlyoffice":
        environment["COLLABORATION_SERVICE_NAME"] = "collboration-onlyoffice"
        environment["COLLABORATION_APP_NAME"] = "OnlyOffice"
        environment["COLLABORATION_APP_PRODUCT"] = "OnlyOffice"
        environment["COLLABORATION_APP_ADDR"] = "https://onlyoffice"
        environment["COLLABORATION_APP_ICON"] = "https://onlyoffice/web-apps/apps/documenteditor/main/resources/img/favicon.ico"
    elif name == "fakeoffice":
        environment["COLLABORATION_SERVICE_NAME"] = "collaboration-fakeoffice"
        environment["COLLABORATION_APP_NAME"] = "FakeOffice"
        environment["COLLABORATION_APP_PRODUCT"] = "Microsoft"
        environment["COLLABORATION_APP_ADDR"] = "http://fakeoffice:8080"

    environment["COLLABORATION_WOPI_SRC"] = "http://%s:9300" % service_name

    return startOpenCloudService("collaboration", service_name, environment)

def tikaService():
    return [{
        "name": "tika",
        "image": APACHE_TIKA,
        # tika 4 discovers its plugins relative to the image working directory,
        # the workspace default would leave the pipes fetchers empty
        "directory": "/opt/tika-server",
        "environment": {
            # the thumbnail preset ships inert, this activates it
            "TIKA_PRESETS": "thumbnail",
        },
        "detach": True,
    }, {
        "name": "wait-for-tika-service",
        "image": OC_CI_WAIT_FOR,
        "commands": [
            "wait-for -host tika -port 9998 -timeout 300",
        ],
    }]

def openSearchService():
    return [{
        "name": "open-search",
        "image": OPEN_SEARCH,
        "environment": {
            "discovery.type": "single-node",
            "DISABLE_INSTALL_DEMO_CONFIG": True,
            "DISABLE_SECURITY_PLUGIN": True,
        },
        "entrypoint": ["/usr/share/opensearch/opensearch-docker-entrypoint.sh", "opensearch"],
    }]

def waitForOpenSearch():
    return [{
        "name": "wait-for-open-search",
        "image": OC_CI_ALPINE,
        "commands": [
            "bash -c '" +
            "until curl -sS \"http://open-search:9200/_cat/health?h=status\" | grep \"green\\|yellow\"; do\n" +
            "  echo \"Waiting for http://open-search:9200 to be healthy...\"\n" +
            "  sleep 5\n" +
            "done\n" +
            "echo \"http://open-search:9200 healthy...\"\n" +
            "'",
        ],
    }]

def imagorServices():
    environment = {
        # the parity suite posts every image, and there is nothing to sign with
        "IMAGOR_UNSAFE": True,
        "UPLOAD_LOADER_ENABLE": True,
        "HTTP_LOADER_DISABLE": True,
        # the limits of the thumbnails service, so both sides refuse the same
        # requests; keep in step with imagortest.Args, which configures imagor
        # the same way when the suite starts it through testcontainers
        "VIPS_MAX_WIDTH": 7680,
        "VIPS_MAX_HEIGHT": 7680,
        "VIPS_MAX_ANIMATION_FRAMES": 100,
        # quoted: a number this large reaches the container as 5e+07, which imagor cannot parse
        "UPLOAD_LOADER_MAX_ALLOWED_SIZE": "50000000",
        "IMAGOR_PROCESS_CONCURRENCY": -1,
    }

    return [
        {
            "name": "imagor",
            "image": IMAGOR,
            "environment": environment,
        },
        {
            "name": "imagor-magick",
            "image": IMAGOR_MAGICK,
            "environment": environment,
        },
    ]

def waitForImagor():
    return [{
        "name": "wait-for-imagor",
        "image": OC_CI_ALPINE,
        "commands": [
            "bash -c '" +
            "for host in imagor imagor-magick; do\n" +
            "  until curl -sS -o /dev/null \"http://$host:8000/\"; do\n" +
            "    echo \"Waiting for http://$host:8000 to be healthy...\"\n" +
            "    sleep 2\n" +
            "  done\n" +
            "  echo \"http://$host:8000 healthy...\"\n" +
            "done\n" +
            "'",
        ],
    }]

def logRequests():
    return [{
        "name": "api-test-failure-logs",
        "image": OC_CI_PHP % DEFAULT_PHP_VERSION,
        "commands": [
            "cat %s/tests/acceptance/logs/failed.log" % dirs["base"],
        ],
        "when": {
            "status": [
                "failure",
            ],
        },
    }]

def waitForServices(name, services = []):
    commands = []

    for service in services:
        host, port = service.split(":", 1)
        commands.append(
            "wait-for -host %s -port %s -timeout 300" % (host, port),
        )

    return [{
        "name": "wait-for-%s" % name,
        "image": OC_CI_WAIT_FOR,
        "commands": commands,
    }]

def openCloudHealthCheck(name, services = []):
    commands = []
    timeout = 300
    curl_command = ["timeout %s bash -c 'while [ $(curl -s %s/%s ", "-w %{http_code} -o /dev/null) != 200 ]; do sleep 1; done'"]
    for service in services:
        commands.append(curl_command[0] % (timeout, service, "healthz") + curl_command[1])
        commands.append(curl_command[0] % (timeout, service, "readyz") + curl_command[1])

    return [{
        "name": "health-check-%s" % name,
        "image": OC_CI_ALPINE,
        "commands": commands,
    }]

def collaboraService():
    return [
        {
            "name": "collabora",
            "image": COLLABORA_CODE,
            "environment": {
                "DONT_GEN_SSL_CERT": "set",
                "extra_params": "--o:ssl.enable=true --o:ssl.termination=true --o:welcome.enable=false --o:net.frame_ancestors=%s" % OC_URL,
            },
            "commands": [
                "coolconfig generate-proof-key",
                "bash /start-collabora-online.sh",
            ],
        },
    ]

def onlyofficeService():
    return [
        {
            "name": "onlyoffice",
            "image": ONLYOFFICE_DOCUMENT_SERVER,
            "environment": {
                "WOPI_ENABLED": True,
                "USE_UNAUTHORIZED_STORAGE": True,  # self signed certificates
                # the image comes with the fonts already generated: regenerating them
                # restarts the document server about 30 s after it is first ready, and
                # the collaboration service can fail to fetch the discovery during that
                # restart (https://github.com/opencloud-eu/opencloud/issues/3994)
                "GENERATE_FONTS": False,
            },
            "commands": [
                "cp %s/tests/config/woodpecker/only-office.json /etc/onlyoffice/documentserver/local.json" % dirs["base"],
                "openssl req -x509 -newkey rsa:4096 -keyout onlyoffice.key -out onlyoffice.crt -sha256 -days 365 -batch -nodes",
                "mkdir -p /var/www/onlyoffice/Data/certs",
                "cp onlyoffice.key /var/www/onlyoffice/Data/certs/",
                "cp onlyoffice.crt /var/www/onlyoffice/Data/certs/",
                "chmod 400 /var/www/onlyoffice/Data/certs/onlyoffice.key",
                "/app/ds/run-document-server.sh",
            ],
        },
    ]

def waitForWebOffices(services = []):
    commands = []
    if not services:
        return []

    for service in services:
        commands.append(
            "timeout 300 bash -c " +
            "'while [ `curl %s/hosting/discovery" % service +
            " -w \"%{http_code}\" -o /dev/null -sk` != \"200\" ]; do " +
            "echo \"Waiting...\" && sleep 2; done'",
        )
    return [
        {
            "name": "wait-for-weboffices",
            "image": OC_CI_ALPINE,
            "commands": commands,
        },
    ]

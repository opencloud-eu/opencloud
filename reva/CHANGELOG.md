# Changelog

## [3.2.0](https://github.com/opencloud-eu/reva/releases/tag/v3.2.0) - 2026-12-21

### ❤️ Thanks to all contributors! ❤️

@MahdiBaghbani, @NickWalters, @aduffeck, @asaah262, @austinclamon, @butonic, @dschmidt, @pbleser-oc, @rhafer, @treee111, @v-scharf

### 🐛 Bug Fixes

- fix(posix): assimilate files with a newline in their name [[#1212](https://github.com/opencloud-eu/reva/pull/1212)]
- fix(decomposedfs): don't leave a version behind when a restore fails [[#1193](https://github.com/opencloud-eu/reva/pull/1193)]
- fix(posix): log at once when inotifywait can't watch a new directory [[#1211](https://github.com/opencloud-eu/reva/pull/1211)]
- fix(logsafe): redact the public-token and oc-jwt-sig query parameters [[#1191](https://github.com/opencloud-eu/reva/pull/1191)]
- fix(applicationauth): report NOT_FOUND for an unknown app password [[#1164](https://github.com/opencloud-eu/reva/pull/1164)]
- fix(decomposedfs): require PurgeRecycle to empty a space's trash bin [[#1230](https://github.com/opencloud-eu/reva/pull/1230)]
- fix(tus): don't return permissions for public link uploads [[#1197](https://github.com/opencloud-eu/reva/pull/1197)]
- fix(ocm): report the locks of received shares [[#1126](https://github.com/opencloud-eu/reva/pull/1126)]
- fix(mime): map flac to audio/flac [[#1216](https://github.com/opencloud-eu/reva/pull/1216)]
- fix(mime): map the opus extension [[#1213](https://github.com/opencloud-eu/reva/pull/1213)]
- fix(ocdav): take creation-with-upload metadata from the dataprovider [[#1196](https://github.com/opencloud-eu/reva/pull/1196)]
- fix(ocdav): escape quotes in the Content-Disposition filename [[#1183](https://github.com/opencloud-eu/reva/pull/1183)]
- test(posix): set up one environment for the watcher race specs [[#1189](https://github.com/opencloud-eu/reva/pull/1189)]
- fix(revisioncleanup): report a stopped on-demand run also after its last cleanup [[#1192](https://github.com/opencloud-eu/reva/pull/1192)]
- fix(posix): let the test environment wait for the watcher's watches [[#1182](https://github.com/opencloud-eu/reva/pull/1182)]
- fix(rgrpc): don't panic when stopping a server whose services failed to start [[#1176](https://github.com/opencloud-eu/reva/pull/1176)]
- fix(metadata): change the etag of the disk storage on every write [[#1186](https://github.com/opencloud-eu/reva/pull/1186)]
- fix(posix): restore revisions atomically [[#1144](https://github.com/opencloud-eu/reva/pull/1144)]
- fix(upload): keep the tenant of the space owner in the session [[#1162](https://github.com/opencloud-eu/reva/pull/1162)]
- fix(decomposedfs): remove a purged space from the share and empty type indexes [[#1174](https://github.com/opencloud-eu/reva/pull/1174)]
- Let walker callers handle directories that can't be listed [[#1052](https://github.com/opencloud-eu/reva/pull/1052)]
- Hold the node lock while moving a posix node [[#1172](https://github.com/opencloud-eu/reva/pull/1172)]
- fix(ace): return an error for unreadable ACEs instead of panicking [[#1184](https://github.com/opencloud-eu/reva/pull/1184)]
- fix(posix): find space roots with the whole space path template [[#879](https://github.com/opencloud-eu/reva/pull/879)]
- fix(ocdav): check If-Match on missing files and accept If-Match: * [[#1088](https://github.com/opencloud-eu/reva/pull/1088)]
- fix(ocdav): honor If-None-Match: * on PUT and TUS create [[#1087](https://github.com/opencloud-eu/reva/pull/1087)]
- fix: don't log public link tokens and other tokens that give access [[#1136](https://github.com/opencloud-eu/reva/pull/1136)]
- fix(ocm): compare peer IP addresses by value [[#1169](https://github.com/opencloud-eu/reva/pull/1169)]
- fix(posix): scan the right path in the GPFS audit log watcher [[#1129](https://github.com/opencloud-eu/reva/pull/1129)]
- fix(decomposedfs): leave out pseudo space types in a revision cleanup of all spaces [[#1160](https://github.com/opencloud-eu/reva/pull/1160)]
- fix(upload): keep the tenant of the uploading user in the session [[#1141](https://github.com/opencloud-eu/reva/pull/1141)]
- fix(appauth): skip expired app passwords [[#1094](https://github.com/opencloud-eu/reva/pull/1094)]
- fix(utils): tell a failed permission check apart from a denial [[#1139](https://github.com/opencloud-eu/reva/pull/1139)]
- fix(publicshare): cancel the stat budget when the deadline has passed [[#1142](https://github.com/opencloud-eu/reva/pull/1142)]
- fix(publicshares): drop outdated in-memory attempts of unused public links [[#1152](https://github.com/opencloud-eu/reva/pull/1152)]
- fix(publicshares): count every wrong password of a public link [[#1150](https://github.com/opencloud-eu/reva/pull/1150)]
- fix(posix): stale metadata cache after 'opencloud posixfs scan' [[#962](https://github.com/opencloud-eu/reva/pull/962)]
- fix(posix): stop the fs watcher when the storage shuts down [[#1114](https://github.com/opencloud-eu/reva/pull/1114)]
- perf(upload): take the node TouchFile reports instead of reading it back [[#1040](https://github.com/opencloud-eu/reva/pull/1040)]

### 📈 Enhancement

- feat(ocdav): support WebDAV PUT requests without a known content length (e.g. Transfer-Encoding: chunked) [[#1209](https://github.com/opencloud-eu/reva/pull/1209)]
- perf(decomposedfs): reduce the cost of listing storage spaces [[#1185](https://github.com/opencloud-eu/reva/pull/1185)]
- feat(publicshares): limit failed password attempts for public links [[#1098](https://github.com/opencloud-eu/reva/pull/1098)]

### ✅ Tests

- test(posix): let the Watch spec end its watcher before its directory goes [[#1202](https://github.com/opencloud-eu/reva/pull/1202)]
- test(rgrpc,rhttp): use the jwt token manager in the server tests [[#1201](https://github.com/opencloud-eu/reva/pull/1201)]
- test(posix): wait for the content of '.CURRENT' before guessing a revision name [[#1166](https://github.com/opencloud-eu/reva/pull/1166)]
- test(posix): set up the watcher race spec again when its space root is not watched [[#1131](https://github.com/opencloud-eu/reva/pull/1131)]
- test(posix): don't leak the permissions of the DeleteRevision specs [[#1145](https://github.com/opencloud-eu/reva/pull/1145)]
- test(publicshares): cover a store that keeps or accepts no failed attempts [[#1156](https://github.com/opencloud-eu/reva/pull/1156)]
- tests: bump the API tests commit id [[#1143](https://github.com/opencloud-eu/reva/pull/1143)]

### 📦️ Dependencies

- build(deps): bump github.com/klauspost/compress from 1.20.1 to 1.20.2 in the go_modules group across 1 directory [[#1188](https://github.com/opencloud-eu/reva/pull/1188)]

## [3.1.0](https://github.com/opencloud-eu/reva/releases/tag/v3.1.0) - 2026-12-07

### ❤️ Thanks to all contributors! ❤️

@Supportlik, @asaah262, @butonic, @dragonchaser, @dschmidt, @fschade, @maki5, @micbar, @pbleser-oc, @rhafer

### ✨ Features

- feat(events): emit ArbitraryMetadataChanged when arbitrary metadata is set or unset [[#898](https://github.com/opencloud-eu/reva/pull/898)]
- feat: 4076: a revision cleanup strategy per type of space [[#1042](https://github.com/opencloud-eu/reva/pull/1042)]
- feat: clean up old revisions according to a cleanup strategy [[#895](https://github.com/opencloud-eu/reva/pull/895)]

### 🐛 Bug Fixes

- fix(appauth): cache token IDs instead of password objects [[#1124](https://github.com/opencloud-eu/reva/pull/1124)]
- fix(posix): only stop the inotifywait processes of crashed posix watchers [[#1108](https://github.com/opencloud-eu/reva/pull/1108)]
- fix(ocm): name the executant in the ocm core share delete event [[#1075](https://github.com/opencloud-eu/reva/pull/1075)]
- fix(revisions): let "auto" thin out by the days of the local time zone [[#1097](https://github.com/opencloud-eu/reva/pull/1097)]
- fix(sciencemesh): use a gateway selector in the shares handler [[#1100](https://github.com/opencloud-eu/reva/pull/1100)]
- fix(ocdav): answer 425 to a COPY of a file being processed [[#1010](https://github.com/opencloud-eu/reva/pull/1010)]
- fix(posix): give new files their id before they get their name [[#1076](https://github.com/opencloud-eu/reva/pull/1076)]
- fix(decomposedfs): replace the space index atomically [[#1082](https://github.com/opencloud-eu/reva/pull/1082)]
- fix: don't cache a nil map after a failed xattr read, and don't panic on one [[#1074](https://github.com/opencloud-eu/reva/pull/1074)]
- ci: raise golangci-lint timeout to 15m [[#1065](https://github.com/opencloud-eu/reva/pull/1065)]
- fix(scope): only accept id based references in the resourceinfo scope [[#1071](https://github.com/opencloud-eu/reva/pull/1071)]
- fix(sharing): return the real status code instead of 500 when updating a share fails [[#1054](https://github.com/opencloud-eu/reva/pull/1054)]
- fix(dataprovider): only warn about an incomplete nats configuration [[#1069](https://github.com/opencloud-eu/reva/pull/1069)]
- docs: 1419: describe the age of a revision as the time it was created [[#1041](https://github.com/opencloud-eu/reva/pull/1041)]
- fix(gateway): issue a view only token only to users without download permission [[#1053](https://github.com/opencloud-eu/reva/pull/1053)]
- fix: take only webdav permissions from ocm permission change notifications [[#1037](https://github.com/opencloud-eu/reva/pull/1037)]
- fix(ocm): use gateway selectors in the received storage and the ocmshares auth manager [[#1034](https://github.com/opencloud-eu/reva/pull/1034)]
- fix(ocm): align ocm share permissions with the shared resource type [[#1035](https://github.com/opencloud-eu/reva/pull/1035)]
- fix(ocm): fix wildcard providers and invite error handling [[#1027](https://github.com/opencloud-eu/reva/pull/1027)]
- fix: set the share jail root as parent id of listed shares [[#1020](https://github.com/opencloud-eu/reva/pull/1020)]

### 📈 Enhancement

- feat(events): add NakWithDelay and NumDelivered to raw.Event [[#1090](https://github.com/opencloud-eu/reva/pull/1090)]
- Auditing NG Part 1 [[#956](https://github.com/opencloud-eu/reva/pull/956)]

### ✅ Tests

- test(posix): wait until a new directory is watched before writing into it [[#1008](https://github.com/opencloud-eu/reva/pull/1008)]
- ci: give the benchmark 30 minutes and sample every GetMD [[#1063](https://github.com/opencloud-eu/reva/pull/1063)]
- test(decomposedfs): run the lookup specs and update them to the current layout [[#1050](https://github.com/opencloud-eu/reva/pull/1050)]

### 📦️ Dependencies

- chore(deps): bump golang.org/x/sys from 0.48.0 to 0.49.0 [[#983](https://github.com/opencloud-eu/reva/pull/983)]
- chore(deps): bump go.opentelemetry.io/otel/sdk from 1.46.0 to 1.47.0 in the go_modules group across 1 directory [[#1004](https://github.com/opencloud-eu/reva/pull/1004)]

## [3.0.1](https://github.com/opencloud-eu/reva/releases/tag/v3.0.1) - 2026-11-17

### ❤️ Thanks to all contributors! ❤️

@aduffeck

### 🐛 Bug Fixes

- Change module path to github.com/opencloud-eu/reva/v3 [[#1019](https://github.com/opencloud-eu/reva/pull/1019)]

## [3.0.0](https://github.com/opencloud-eu/reva/releases/tag/v3.0.0) - 2026-11-17

### ❤️ Thanks to all contributors! ❤️

@aduffeck, @butonic, @dragonchaser, @pbleser-oc

### 💥 Breaking changes

- Merge Workpackages back to main [[#957](https://github.com/opencloud-eu/reva/pull/957)]

### 🔒 Security

- Reject node ids and revision keys that leave the space [[#1014](https://github.com/opencloud-eu/reva/pull/1014)]

### ✨ Features

- feat(tags): trim tags and add validation before adding them [[#1005](https://github.com/opencloud-eu/reva/pull/1005)]

### 🐛 Bug Fixes

- fix(publicshareprovider): do not fail listing public shares when the metadata space is not accessible [[#996](https://github.com/opencloud-eu/reva/pull/996)]

### 📈 Enhancement

- feat(spaces): allow managing spaces through the server [[#994](https://github.com/opencloud-eu/reva/pull/994)]

## [2.52.3](https://github.com/opencloud-eu/reva/releases/tag/v2.52.3) - 2026-11-11

### ❤️ Thanks to all contributors! ❤️

@aduffeck, @butonic

### 🐛 Bug Fixes

- Fix files stuck in processing after an interrupted synchronous upload [[#976](https://github.com/opencloud-eu/reva/pull/976)]
- storage: return typed results from write operations [[#986](https://github.com/opencloud-eu/reva/pull/986)]

## [2.52.2](https://github.com/opencloud-eu/reva/releases/tag/v2.52.2) - 2026-11-10

### ❤️ Thanks to all contributors! ❤️

@AlexAndBear, @VicDeo, @aduffeck, @butonic, @dschmidt, @kulmann, @maki5, @pbleser-oc, @rhafer, @v-scharf

### 🐛 Bug Fixes

- Limit inviteAcceptDialog values to URL path or base that exactly matc… [[#924](https://github.com/opencloud-eu/reva/pull/924)]
- fix(metrics): record the metadata lock hold time once per lock [[#979](https://github.com/opencloud-eu/reva/pull/979)]
- fix(decomposedfs): return NotFound when restoring a missing trash item [[#982](https://github.com/opencloud-eu/reva/pull/982)]
- fix(eventsmiddleware): read the grantee group of removed shares into the group id [[#981](https://github.com/opencloud-eu/reva/pull/981)]
- fix(mime): map the ora extension to image/openraster [[#975](https://github.com/opencloud-eu/reva/pull/975)]
- fix(mime): map the comic book archive extensions to their own types [[#974](https://github.com/opencloud-eu/reva/pull/974)]
- fix(mime): map ai to application/illustrator [[#973](https://github.com/opencloud-eu/reva/pull/973)]
- fix(mime): map the cr3 extension [[#972](https://github.com/opencloud-eu/reva/pull/972)]
- fix(decomposedfs): delete all blobs when purging a space [[#971](https://github.com/opencloud-eu/reva/pull/971)]
- fix(mime): map the 3mf, blend, fb2, ipynb and kra extensions [[#970](https://github.com/opencloud-eu/reva/pull/970)]
- fix(tags): free a slot for each removed tag [[#968](https://github.com/opencloud-eu/reva/pull/968)]
- fix(metrics): clarify the help texts of the upload session metrics [[#955](https://github.com/opencloud-eu/reva/pull/955)]
- fix(mime): map the m4b and azw3 extensions [[#965](https://github.com/opencloud-eu/reva/pull/965)]
- fix: escape realm in WWW-Authenticate challenges [[#920](https://github.com/opencloud-eu/reva/pull/920)]

### 📦️ Dependencies

- chore(deps): bump github.com/thanhpk/randstr from 1.0.6 to 1.0.7 [[#980](https://github.com/opencloud-eu/reva/pull/980)]
- chore(deps): bump the go_modules group across 1 directory with 2 updates [[#931](https://github.com/opencloud-eu/reva/pull/931)]
- chore(deps): bump github.com/go-playground/validator/v10 from 10.30.3 to 10.30.5 [[#826](https://github.com/opencloud-eu/reva/pull/826)]
- chore(deps): bump github.com/go-playground/locales from 0.14.1 to 0.14.2 [[#835](https://github.com/opencloud-eu/reva/pull/835)]

## [2.52.1](https://github.com/opencloud-eu/reva/releases/tag/v2.52.1) - 2026-10-27

### ❤️ Thanks to all contributors! ❤️

@v-scharf

### 🐛 Bug Fixes

- fix(sharesstorageprovider): reject a share deleted by its mount point [[#917](https://github.com/opencloud-eu/reva/pull/917)]

## [2.52.0](https://github.com/opencloud-eu/reva/releases/tag/v2.52.0) - 2026-10-26

### ❤️ Thanks to all contributors! ❤️

@AlexAndBear, @NickWalters, @VicDeo, @aduffeck, @butonic, @dragonchaser, @dschmidt, @fschade, @junkerderprovinz, @kulmann, @maki5, @micbar, @pbleser-oc, @v-scharf

### 🐛 Bug Fixes

- Require parent permissions to delete or move a resource [[#916](https://github.com/opencloud-eu/reva/pull/916)]
- fix(storageprovider): restrict possibility for sharee to remove the owner resource [[#897](https://github.com/opencloud-eu/reva/pull/897)]
- fix: unlock the OS thread when ScopeUserByIds fails [[#899](https://github.com/opencloud-eu/reva/pull/899)]
- fix(ocdav): send basic auth challenge for password protected links followup [[#915](https://github.com/opencloud-eu/reva/pull/915)]
- fix(mime): normalise the extension RegisterMime is handed [[#908](https://github.com/opencloud-eu/reva/pull/908)]
- fix(ocdav): send basic auth challenge for password protected links [[#904](https://github.com/opencloud-eu/reva/pull/904)]
- fix(mime): map the rw2 extension [[#905](https://github.com/opencloud-eu/reva/pull/905)]
- fix(wopi): register the zmd extension the way the mime table spells it [[#907](https://github.com/opencloud-eu/reva/pull/907)]
- fix: do not delete the destination of a move across spaces [[#891](https://github.com/opencloud-eu/reva/pull/891)]
- fix move return [[#892](https://github.com/opencloud-eu/reva/pull/892)]
- fix(ocm): use a public-only client for WAYF provider discovery [[#814](https://github.com/opencloud-eu/reva/pull/814)]
- rename the space root before purging it [[#876](https://github.com/opencloud-eu/reva/pull/876)]
- fix(posix): retry a failed file once its ctime changes [[#809](https://github.com/opencloud-eu/reva/pull/809)]
- fix(posix): re-assimilate moved and changed files during a scan [[#808](https://github.com/opencloud-eu/reva/pull/808)]
- fix: add config to skip share manager migrations [[#877](https://github.com/opencloud-eu/reva/pull/877)]
- fix: status code during share removal [[#878](https://github.com/opencloud-eu/reva/pull/878)]
- fix: return not found when deleting unknown shares or spaces without … [[#874](https://github.com/opencloud-eu/reva/pull/874)]
- fix(posix): keep files findable by id after their folder is renamed on disk [[#850](https://github.com/opencloud-eu/reva/pull/850)]
- fix(posix): stop on-disk deletes and moves from resetting tree sizes to 0 [[#849](https://github.com/opencloud-eu/reva/pull/849)]
- fix(posix): keep a handle on the blob for the copy target [[#807](https://github.com/opencloud-eu/reva/pull/807)]
- test: wait for the DeleteRevision handler before redelivering [[#861](https://github.com/opencloud-eu/reva/pull/861)]
- fix filedescriptor leaks [[#847](https://github.com/opencloud-eu/reva/pull/847)]

### 📈 Enhancement

- fix(mime): add the OOXML Visio types [[#900](https://github.com/opencloud-eu/reva/pull/900)]
- Map .hif files to image/heif [[#911](https://github.com/opencloud-eu/reva/pull/911)]
- feat: add default_quota to the spaces capability [[#880](https://github.com/opencloud-eu/reva/pull/880)]
- fix(appprovider): pick a deterministic app when open with web names none [[#875](https://github.com/opencloud-eu/reva/pull/875)]
- feat: make space2share migration repeatable [[#864](https://github.com/opencloud-eu/reva/pull/864)]
- Harden unshare [[#856](https://github.com/opencloud-eu/reva/pull/856)]
- feat: run decomposedfs on foreign metadata via metadata_prefix [[#859](https://github.com/opencloud-eu/reva/pull/859)]

### ✅ Tests

- fix: retry removing the tombstone of a purged space [[#889](https://github.com/opencloud-eu/reva/pull/889)]
- try to remove the share migration lock on SIGTERM [[#869](https://github.com/opencloud-eu/reva/pull/869)]
- fix: separate cronjobs for different tasks [[#868](https://github.com/opencloud-eu/reva/pull/868)]
- fix: wait for inotify to react [[#863](https://github.com/opencloud-eu/reva/pull/863)]

## [2.51.0](https://github.com/opencloud-eu/reva/releases/tag/v2.51.0) - 2026-10-05

### ❤️ Thanks to all contributors! ❤️

@NickWalters, @aduffeck, @butonic, @fschade, @maki5, @micbar, @pReya, @rhafer

### ✨ Features

- Add "guestlinks" authmanager [[#822](https://github.com/opencloud-eu/reva/pull/822)]

### ✅ Tests

- remove flakiness from tests [[#846](https://github.com/opencloud-eu/reva/pull/846)]

### 📈 Enhancement

- Add new editor roles [[#834](https://github.com/opencloud-eu/reva/pull/834)]
- feat(appprovider): forward the mobile parameter to the app [[#830](https://github.com/opencloud-eu/reva/pull/830)]

### 🐛 Bug Fixes

- Issue/827 [[#829](https://github.com/opencloud-eu/reva/pull/829)]

### 📦️ Dependencies

- chore(deps): bump github.com/gofrs/flock from 0.13.0 to 0.13.1 [[#823](https://github.com/opencloud-eu/reva/pull/823)]
- chore(deps): bump github.com/go-sql-driver/mysql from 1.10.0 to 1.10.1 [[#824](https://github.com/opencloud-eu/reva/pull/824)]
- chore(deps): bump github.com/coreos/go-oidc/v3 from 3.20.0 to 3.21.0 [[#818](https://github.com/opencloud-eu/reva/pull/818)]
- chore(deps): bump github.com/go-playground/universal-translator from 0.18.1 to 0.18.2 [[#817](https://github.com/opencloud-eu/reva/pull/817)]
- chore(deps): bump go.etcd.io/etcd/client/v3 from 3.6.13 to 3.7.1 [[#750](https://github.com/opencloud-eu/reva/pull/750)]
- chore(deps): bump golang.org/x/oauth2 from 0.36.0 to 0.37.0 [[#815](https://github.com/opencloud-eu/reva/pull/815)]
- chore(deps): bump go.opentelemetry.io/otel/exporters/otlp/otlptrace from 1.44.0 to 1.46.0 in the go_modules group across 1 directory [[#812](https://github.com/opencloud-eu/reva/pull/812)]

## [2.50.0](https://github.com/opencloud-eu/reva/releases/tag/v2.50.0) - 2026-09-14

### ❤️ Thanks to all contributors! ❤️

@dschmidt, @maki5, @rhafer

### ✨ Features

- Add support for mail grantees [[#785](https://github.com/opencloud-eu/reva/pull/785)]

### 🐛 Bug Fixes

- feat(auth): cache Argon2 hash calculations [[#793](https://github.com/opencloud-eu/reva/pull/793)]
- fix(decomposedfs): write arbitrary metadata in one go [[#791](https://github.com/opencloud-eu/reva/pull/791)]
- Backport and fix of space membership expired event [[#766](https://github.com/opencloud-eu/reva/pull/766)]

### ✅ Tests

- fix(jsoncs3): wait for init before asserting the migration timeout [[#792](https://github.com/opencloud-eu/reva/pull/792)]

### 📈 Enhancement

- feat(ocdav): expose the video, motionPhoto and livePhoto facets [[#790](https://github.com/opencloud-eu/reva/pull/790)]
- mime: map the Nikon NRW raw extension [[#773](https://github.com/opencloud-eu/reva/pull/773)]
- enhancement(shares/jsoncs3): Shortcut migration on fresh system [[#787](https://github.com/opencloud-eu/reva/pull/787)]

### 📦️ Dependencies

- chore(deps): bump google.golang.org/grpc from 1.83.0 to 1.83.2 in the go_modules group across 1 directory [[#794](https://github.com/opencloud-eu/reva/pull/794)]

## [2.49.0](https://github.com/opencloud-eu/reva/releases/tag/v2.49.0) - 2026-08-20

### ❤️ Thanks to all contributors! ❤️

@JammingBen, @aduffeck, @butonic, @maki5

### 🐛 Bug Fixes

- fix: CleanupStaleShares to not silently skip errors and migrations waiting [[#775](https://github.com/opencloud-eu/reva/pull/775)]
- Set proper upload status if an upload ends at antivirus [[#779](https://github.com/opencloud-eu/reva/pull/779)]
- Use a time.Duration for the ttl config for consistency [[#777](https://github.com/opencloud-eu/reva/pull/777)]
- fix key propagation in for shared resources when restoring version [[#761](https://github.com/opencloud-eu/reva/pull/761)]

### 📈 Enhancement

- make datagateway optional in events [[#778](https://github.com/opencloud-eu/reva/pull/778)]
- feat: add contentType on space [[#770](https://github.com/opencloud-eu/reva/pull/770)]
- Extend upload sessions to hold more explicit state information [[#764](https://github.com/opencloud-eu/reva/pull/764)]
- expose Nak & Term in raw event interface [[#768](https://github.com/opencloud-eu/reva/pull/768)]

### 📦️ Dependencies

- chore(deps): bump google.golang.org/protobuf from 1.36.11 to 1.36.12 [[#782](https://github.com/opencloud-eu/reva/pull/782)]
- chore(deps): bump golang.org/x/crypto from 0.54.0 to 0.55.0 [[#776](https://github.com/opencloud-eu/reva/pull/776)]
- chore(deps): bump go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc from 0.69.0 to 0.70.0 [[#765](https://github.com/opencloud-eu/reva/pull/765)]
- chore(deps): bump github.com/rogpeppe/go-internal from 1.15.0 to 1.16.0 [[#760](https://github.com/opencloud-eu/reva/pull/760)]
- chore(deps): bump github.com/go-git/go-git/v5 from 5.19.1 to 5.19.2 in the go_modules group across 1 directory [[#762](https://github.com/opencloud-eu/reva/pull/762)]

## [2.48.0](https://github.com/opencloud-eu/reva/releases/tag/v2.48.0) - 2026-08-03

### ❤️ Thanks to all contributors! ❤️

@aduffeck, @rhafer, @v-scharf

### 📈 Enhancement

- Add a helper which checks if a resource is still being processed [[#742](https://github.com/opencloud-eu/reva/pull/742)]
- enhancement: Add database name to kv log output [[#748](https://github.com/opencloud-eu/reva/pull/748)]

### 🐛 Bug Fixes

- Do not disregard disabled spaces when propagating changes [[#751](https://github.com/opencloud-eu/reva/pull/751)]
- fix(metadata/hybrid): Avoid resurrecting space root directory [[#739](https://github.com/opencloud-eu/reva/pull/739)]

### 📦️ Dependencies

- chore: bump go dependencies [[#757](https://github.com/opencloud-eu/reva/pull/757)]
- chore(deps): bump github.com/coreos/go-oidc/v3 from 3.18.0 to 3.20.0 [[#755](https://github.com/opencloud-eu/reva/pull/755)]
- chore(deps): bump github.com/cheggaaa/pb/v3 from 3.1.7 to 3.2.0 [[#754](https://github.com/opencloud-eu/reva/pull/754)]
- chore(deps): bump github.com/onsi/ginkgo/v2 from 2.31.0 to 2.32.0 [[#753](https://github.com/opencloud-eu/reva/pull/753)]
- chore(deps): bump github.com/prometheus/client_golang from 1.23.2 to 1.24.1 [[#749](https://github.com/opencloud-eu/reva/pull/749)]
- chore(deps): bump github.com/go-chi/chi/v5 from 5.3.0 to 5.3.1 [[#741](https://github.com/opencloud-eu/reva/pull/741)]
- chore(deps): bump golang.org/x/crypto from 0.53.0 to 0.54.0 [[#735](https://github.com/opencloud-eu/reva/pull/735)]

## [2.47.0](https://github.com/opencloud-eu/reva/releases/tag/v2.47.0) - 2026-07-14

### ❤️ Thanks to all contributors! ❤️

@aduffeck, @dschmidt, @fschade, @micbar, @michaelstingl, @rhafer

### 🐛 Bug Fixes

- Fix Metadata locking and Reading for decomposedfs and align defaults with OpenCloud [[#722](https://github.com/opencloud-eu/reva/pull/722)]
- Fix warming up the id cache for the user storage [[#727](https://github.com/opencloud-eu/reva/pull/727)]
- fix(decomposedfs): merge service account permissions with node grants [[#723](https://github.com/opencloud-eu/reva/pull/723)]
- fix: retry xattr.List on ERANGE/E2BIG [[#717](https://github.com/opencloud-eu/reva/pull/717)]
- fix: space delete unit test [[#716](https://github.com/opencloud-eu/reva/pull/716)]
- fix: status codes on DeleteStorageSpace [[#691](https://github.com/opencloud-eu/reva/pull/691)]
- Prevent access to internal files and folders [[#681](https://github.com/opencloud-eu/reva/pull/681)]
- fix(tus): Upload checksum validation [[#677](https://github.com/opencloud-eu/reva/pull/677)]

### 📈 Enhancement

- feat(tus): return etag and permissions after the last TUS chunk [[#718](https://github.com/opencloud-eu/reva/pull/718)]
- Sync uploads incrementally to avoid fsync freezes [[#720](https://github.com/opencloud-eu/reva/pull/720)]
- feat: add more roles [[#671](https://github.com/opencloud-eu/reva/pull/671)]

### 📚 Documentation

- doc: Update docs related to how the changelog works [[#708](https://github.com/opencloud-eu/reva/pull/708)]

### 📦️ Dependencies

- chore(deps): bump go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc from 0.68.0 to 0.69.0 [[#736](https://github.com/opencloud-eu/reva/pull/736)]
- chore(deps): bump github.com/go-ldap/ldap/v3 from 3.4.12 to 3.4.13 [[#733](https://github.com/opencloud-eu/reva/pull/733)]
- chore(deps): bump github.com/minio/minio-go/v7 from 7.1.0 to 7.2.1 [[#734](https://github.com/opencloud-eu/reva/pull/734)]
- chore(deps): bump go.etcd.io/etcd/client/v3 from 3.6.11 to 3.6.13 [[#732](https://github.com/opencloud-eu/reva/pull/732)]
- chore(deps): bump github.com/prometheus/alertmanager from 0.31.1 to 0.33.1 [[#731](https://github.com/opencloud-eu/reva/pull/731)]
- chore(deps): bump golang.org/x/image from 0.38.0 to 0.41.0 in the go_modules group across 1 directory [[#726](https://github.com/opencloud-eu/reva/pull/726)]
- chore(deps): bump google.golang.org/grpc from 1.81.1 to 1.82.0 [[#724](https://github.com/opencloud-eu/reva/pull/724)]
- chore(deps): bump github.com/tus/tusd/v2 from 2.9.2 to 2.10.0 [[#725](https://github.com/opencloud-eu/reva/pull/725)]
- chore(deps): bump github.com/go-chi/chi/v5 from 5.2.5 to 5.3.0 [[#715](https://github.com/opencloud-eu/reva/pull/715)]
- chore(deps): bump github.com/nats-io/nats-server/v2 from 2.14.2 to 2.14.3 [[#721](https://github.com/opencloud-eu/reva/pull/721)]
- chore(deps): bump github.com/rogpeppe/go-internal from 1.14.1 to 1.15.0 [[#719](https://github.com/opencloud-eu/reva/pull/719)]
- chore(deps): bump github.com/nats-io/nats.go from 1.51.0 to 1.52.0 [[#714](https://github.com/opencloud-eu/reva/pull/714)]
- chore(deps): bump github.com/segmentio/kafka-go from 0.4.50 to 0.4.51 [[#706](https://github.com/opencloud-eu/reva/pull/706)]
- chore(deps): bump github.com/onsi/gomega from 1.40.0 to 1.42.1 [[#704](https://github.com/opencloud-eu/reva/pull/704)]
- chore(deps): bump golang.org/x/text from 0.37.0 to 0.38.0 [[#705](https://github.com/opencloud-eu/reva/pull/705)]
- chore(deps): bump github.com/rs/zerolog from 1.35.0 to 1.35.1 [[#699](https://github.com/opencloud-eu/reva/pull/699)]
- chore(deps): bump github.com/ceph/go-ceph from 0.39.0 to 0.40.0 [[#689](https://github.com/opencloud-eu/reva/pull/689)]
- chore(deps): bump go.mongodb.org/mongo-driver from 1.17.6 to 1.17.7 in the go_modules group across 1 directory [[#694](https://github.com/opencloud-eu/reva/pull/694)]
- chore(deps): bump github.com/onsi/ginkgo/v2 from 2.28.1 to 2.31.0 [[#690](https://github.com/opencloud-eu/reva/pull/690)]
- chore(deps): bump go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc from 1.43.0 to 1.44.0 [[#684](https://github.com/opencloud-eu/reva/pull/684)]
- chore(deps): bump github.com/nats-io/nats-server/v2 from 2.14.0 to 2.14.2 [[#683](https://github.com/opencloud-eu/reva/pull/683)]
- chore(deps): bump go.opentelemetry.io/otel from 1.43.0 to 1.44.0 [[#667](https://github.com/opencloud-eu/reva/pull/667)]
- chore(deps): bump github.com/fsnotify/fsnotify from 1.8.0 to 1.10.1 [[#630](https://github.com/opencloud-eu/reva/pull/630)]

## [2.46.3](https://github.com/opencloud-eu/reva/releases/tag/v2.46.3) - 2026-06-10

### ❤️ Thanks to all contributors! ❤️

@aduffeck, @butonic, @dragotin, @michaelstingl, @rhafer

### 🐛 Bug Fixes

- Warmup space root id cache during start up already [[#669](https://github.com/opencloud-eu/reva/pull/669)]
- fix: Add members to SpaceEnabled/Disabled Events [[#657](https://github.com/opencloud-eu/reva/pull/657)]
- Improve apptoken jsoncs3 update behavior [[#663](https://github.com/opencloud-eu/reva/pull/663)]
- prevent unwanted binary decoding [[#664](https://github.com/opencloud-eu/reva/pull/664)]
- fix(ocdav): encode oc:downloadURL path so filenames with "%" round-trip [[#653](https://github.com/opencloud-eu/reva/pull/653)]
- fix(ocdav): create the file on LOCK of a non-existent path [[#652](https://github.com/opencloud-eu/reva/pull/652)]

### 📦️ Dependencies

- chore(deps): bump github.com/go-playground/validator/v10 from 10.30.2 to 10.30.3 [[#662](https://github.com/opencloud-eu/reva/pull/662)]

## [2.46.2](https://github.com/opencloud-eu/reva/releases/tag/v2.46.2) - 2026-06-02

### ❤️ Thanks to all contributors! ❤️

@dragonchaser

## [2.46.1](https://github.com/opencloud-eu/reva/releases/tag/v2.46.1) - 2026-06-01

### ❤️ Thanks to all contributors! ❤️

@ScharfViktor, @aduffeck

### 🐛 Bug Fixes

- Migrate disabled spaces [[#649](https://github.com/opencloud-eu/reva/pull/649)]
- fix: added /dav/public-files/ to Unprotected routes [[#648](https://github.com/opencloud-eu/reva/pull/648)]

### 📦️ Dependencies

- chore(deps): bump golang.org/x/text from 0.36.0 to 0.37.0 [[#643](https://github.com/opencloud-eu/reva/pull/643)]

## [2.46.0](https://github.com/opencloud-eu/reva/releases/tag/v2.46.0) - 2026-05-21

### ❤️ Thanks to all contributors! ❤️

@aduffeck, @rhafer

### 🐛 Bug Fixes

- fix(sharing/jsoncs3): Reject Write Requests while migration is running [[#642](https://github.com/opencloud-eu/reva/pull/642)]
- Revert "Fall back to disk if ids aren't available from the cache" [[#644](https://github.com/opencloud-eu/reva/pull/644)]
- Log nats connection issues and trigger a shutdown if reconnecting failed [[#640](https://github.com/opencloud-eu/reva/pull/640)]
- ldap: Set a default request timeout [[#637](https://github.com/opencloud-eu/reva/pull/637)]

### 📈 Enhancement

- Retry nats requests in the id cache [[#641](https://github.com/opencloud-eu/reva/pull/641)]

### 📦️ Dependencies

- chore(deps): bump go.etcd.io/etcd/client/v3 from 3.6.10 to 3.6.11 [[#631](https://github.com/opencloud-eu/reva/pull/631)]
- chore(deps): bump the go_modules group across 1 directory with 2 updates [[#636](https://github.com/opencloud-eu/reva/pull/636)]

## [2.45.0](https://github.com/opencloud-eu/reva/releases/tag/v2.45.0) - 2026-05-18

### ❤️ Thanks to all contributors! ❤️

@aduffeck, @rhafer

### ✨ Features

- [feature/guest-links] introduce migration framework and import spacemember shares [[#617](https://github.com/opencloud-eu/reva/pull/617)]
- [feature/guest-links] Manage space membership in shareprovider [[#593](https://github.com/opencloud-eu/reva/pull/593)]

### 📈 Enhancement

- Persist space memberships in share manager [[#634](https://github.com/opencloud-eu/reva/pull/634)]

### 🐛 Bug Fixes

- fix(jsoncs3-sharemanager): Make migrations interruptible [[#627](https://github.com/opencloud-eu/reva/pull/627)]

### 📦️ Dependencies

- chore(deps): bump github.com/go-git/go-git/v5 from 5.18.0 to 5.19.0 in the go_modules group across 1 directory [[#628](https://github.com/opencloud-eu/reva/pull/628)]

## [2.44.0](https://github.com/opencloud-eu/reva/releases/tag/v2.44.0) - 2026-05-11

### ❤️ Thanks to all contributors! ❤️

@ScharfViktor, @aduffeck, @butonic, @rhafer

### 🐛 Bug Fixes

- Skip internal dirs entirely, including all children [[#622](https://github.com/opencloud-eu/reva/pull/622)]
- Fix nats ttl [[#614](https://github.com/opencloud-eu/reva/pull/614)]
- Fix invalidating the id cache recursively [[#610](https://github.com/opencloud-eu/reva/pull/610)]
- Fix performance issue by changingthe  key format of the id cache in posix fs [[#602](https://github.com/opencloud-eu/reva/pull/602)]

### 📈 Enhancement

- Expose WarmupIDCache, it's gonna be used by a "scan" command later [[#621](https://github.com/opencloud-eu/reva/pull/621)]
- fix(users): improve LDAP error handling [[#618](https://github.com/opencloud-eu/reva/pull/618)]

### 📦️ Dependencies

- chore(deps): bump github.com/hashicorp/go-plugin from 1.7.0 to 1.8.0 [[#623](https://github.com/opencloud-eu/reva/pull/623)]
- chore(deps): bump github.com/minio/minio-go/v7 from 7.0.99 to 7.1.0 [[#624](https://github.com/opencloud-eu/reva/pull/624)]
- chore(deps): bump github.com/onsi/gomega from 1.39.1 to 1.40.0 [[#620](https://github.com/opencloud-eu/reva/pull/620)]
- chore(deps): bump github.com/go-sql-driver/mysql from 1.9.3 to 1.10.0 [[#619](https://github.com/opencloud-eu/reva/pull/619)]
- chore(deps): bump github.com/nats-io/nats-server/v2 from 2.12.6 to 2.14.0 [[#612](https://github.com/opencloud-eu/reva/pull/612)]
- chore(deps): bump go.etcd.io/etcd/client/v3 from 3.6.8 to 3.6.10 [[#603](https://github.com/opencloud-eu/reva/pull/603)]
- chore(deps): bump github.com/Azure/go-ntlmssp from 0.0.0-20221128193559-754e69321358 to 0.1.1 in the go_modules group across 1 directory [[#605](https://github.com/opencloud-eu/reva/pull/605)]
- chore(deps): bump golang.org/x/sys from 0.42.0 to 0.43.0 [[#601](https://github.com/opencloud-eu/reva/pull/601)]
- chore(deps): bump github.com/mattn/go-sqlite3 from 1.14.37 to 1.14.42 [[#598](https://github.com/opencloud-eu/reva/pull/598)]
- chore(deps): bump github.com/ceph/go-ceph from 0.38.0 to 0.39.0 [[#599](https://github.com/opencloud-eu/reva/pull/599)]

## [2.43.0](https://github.com/opencloud-eu/reva/releases/tag/v2.43.0) - 2026-04-20

### ❤️ Thanks to all contributors! ❤️

@aduffeck, @fschade, @rhafer

### 🐛 Bug Fixes

- Fix race conditions in the hybrid metadata backend [[#594](https://github.com/opencloud-eu/reva/pull/594)]
- fix: error handling in upload session cleanup [[#582](https://github.com/opencloud-eu/reva/pull/582)]

### 📈 Enhancement

- experimental: add darwin watchfs support [[#471](https://github.com/opencloud-eu/reva/pull/471)]
- Tracing [[#596](https://github.com/opencloud-eu/reva/pull/596)]

### 📦️ Dependencies

- chore(deps): bump github.com/nats-io/nats.go from 1.49.0 to 1.51.0 [[#591](https://github.com/opencloud-eu/reva/pull/591)]
- chore(deps): bump github.com/coreos/go-oidc/v3 from 3.17.0 to 3.18.0 [[#586](https://github.com/opencloud-eu/reva/pull/586)]
- chore(deps): bump github.com/go-git/go-git/v5 from 5.17.1 to 5.18.0 in the go_modules group across 1 directory [[#595](https://github.com/opencloud-eu/reva/pull/595)]
- chore(deps): bump github.com/go-playground/validator/v10 from 10.30.1 to 10.30.2 [[#589](https://github.com/opencloud-eu/reva/pull/589)]
- chore(deps): bump go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc from 1.42.0 to 1.43.0 [[#585](https://github.com/opencloud-eu/reva/pull/585)]
- chore(deps): bump go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc from 0.65.0 to 0.68.0 [[#584](https://github.com/opencloud-eu/reva/pull/584)]
- chore(deps): bump github.com/rs/zerolog from 1.34.0 to 1.35.0 [[#583](https://github.com/opencloud-eu/reva/pull/583)]
- chore(deps): bump github.com/go-jose/go-jose/v4 from 4.1.3 to 4.1.4 in the go_modules group across 1 directory [[#581](https://github.com/opencloud-eu/reva/pull/581)]
- chore(deps): bump github.com/onsi/ginkgo/v2 from 2.28.0 to 2.28.1 [[#580](https://github.com/opencloud-eu/reva/pull/580)]
- chore(deps): bump github.com/samber/slog-zerolog/v2 from 2.9.1 to 2.9.2 [[#569](https://github.com/opencloud-eu/reva/pull/569)]
- chore(deps): bump github.com/go-git/go-git/v5 from 5.16.5 to 5.17.1 in the go_modules group across 1 directory [[#579](https://github.com/opencloud-eu/reva/pull/579)]
- chore(deps): bump golang.org/x/image from 0.24.0 to 0.38.0 in the go_modules group across 1 directory [[#577](https://github.com/opencloud-eu/reva/pull/577)]

## [2.42.6](https://github.com/opencloud-eu/reva/releases/tag/v2.42.6) - 2026-03-27

### ❤️ Thanks to all contributors! ❤️

@aduffeck, @rhafer

### 📦️ Dependencies

- chore(deps): bump github.com/nats-io/nats-server/v2 from 2.12.4 to 2.12.6 in the go_modules group across 1 directory [[#568](https://github.com/opencloud-eu/reva/pull/568)]
- chore(deps): bump golang.org/x/oauth2 from 0.35.0 to 0.36.0 [[#565](https://github.com/opencloud-eu/reva/pull/565)]
- chore(deps): bump github.com/nats-io/nats.go from 1.48.0 to 1.49.0 [[#564](https://github.com/opencloud-eu/reva/pull/564)]
- chore(deps): bump github.com/mattn/go-sqlite3 from 1.14.34 to 1.14.37 [[#563](https://github.com/opencloud-eu/reva/pull/563)]
- chore(deps): bump google.golang.org/grpc from 1.79.2 to 1.79.3 in the go_modules group across 1 directory [[#562](https://github.com/opencloud-eu/reva/pull/562)]
- chore(deps): bump golang.org/x/crypto from 0.48.0 to 0.49.0 [[#559](https://github.com/opencloud-eu/reva/pull/559)]
- chore(deps): bump github.com/ceph/go-ceph from 0.37.0 to 0.38.0 [[#560](https://github.com/opencloud-eu/reva/pull/560)]
- chore(deps): bump golang.org/x/sync from 0.19.0 to 0.20.0 [[#558](https://github.com/opencloud-eu/reva/pull/558)]
- chore(deps): bump github.com/tus/tusd/v2 from 2.8.0 to 2.9.2 [[#557](https://github.com/opencloud-eu/reva/pull/557)]
- chore(deps): bump go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc from 1.41.0 to 1.42.0 [[#555](https://github.com/opencloud-eu/reva/pull/555)]
- chore(deps): bump github.com/google/renameio/v2 from 2.0.1 to 2.0.2 [[#495](https://github.com/opencloud-eu/reva/pull/495)]
- chore(deps): bump github.com/minio/minio-go/v7 from 7.0.98 to 7.0.99 [[#553](https://github.com/opencloud-eu/reva/pull/553)]
- chore(deps): bump go.opentelemetry.io/otel/trace from 1.41.0 to 1.42.0 [[#550](https://github.com/opencloud-eu/reva/pull/550)]

## [2.42.5](https://github.com/opencloud-eu/reva/releases/tag/v2.42.5) - 2026-03-09

### ❤️ Thanks to all contributors! ❤️

@aduffeck, @micbar, @rhafer

### 🐛 Bug Fixes

- fix: copy mtime [[#535](https://github.com/opencloud-eu/reva/pull/535)]
- Fix concurrent access to app tokens [[#527](https://github.com/opencloud-eu/reva/pull/527)]
- Fix missing events when changing files on disk with watch_fs enabled [[#530](https://github.com/opencloud-eu/reva/pull/530)]

### 📦️ Dependencies

- chore(deps): bump google.golang.org/grpc from 1.79.1 to 1.79.2 [[#548](https://github.com/opencloud-eu/reva/pull/548)]
- chore(deps): bump go.etcd.io/etcd/client/v3 from 3.6.7 to 3.6.8 [[#546](https://github.com/opencloud-eu/reva/pull/546)]
- chore(deps): bump github.com/mattn/go-sqlite3 from 1.14.33 to 1.14.34 [[#544](https://github.com/opencloud-eu/reva/pull/544)]
- chore(deps): bump go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc from 1.40.0 to 1.41.0 [[#543](https://github.com/opencloud-eu/reva/pull/543)]
- chore(deps): bump google.golang.org/grpc from 1.78.0 to 1.79.1 [[#542](https://github.com/opencloud-eu/reva/pull/542)]
- chore(deps): bump golang.org/x/crypto from 0.47.0 to 0.48.0 [[#539](https://github.com/opencloud-eu/reva/pull/539)]
- chore(deps): bump golang.org/x/oauth2 from 0.34.0 to 0.35.0 [[#537](https://github.com/opencloud-eu/reva/pull/537)]
- chore(deps): bump github.com/cloudflare/circl from 1.6.1 to 1.6.3 in the go_modules group across 1 directory [[#538](https://github.com/opencloud-eu/reva/pull/538)]
- chore(deps): bump filippo.io/edwards25519 from 1.1.0 to 1.1.1 in the go_modules group across 1 directory [[#534](https://github.com/opencloud-eu/reva/pull/534)]
- chore(deps): bump golang.org/x/term from 0.39.0 to 0.40.0 [[#533](https://github.com/opencloud-eu/reva/pull/533)]
- chore(deps): bump github.com/go-chi/chi/v5 from 5.2.4 to 5.2.5 [[#531](https://github.com/opencloud-eu/reva/pull/531)]

## [2.42.4](https://github.com/opencloud-eu/reva/releases/tag/v2.42.4) - 2026-02-12

### ❤️ Thanks to all contributors! ❤️

@aduffeck

### 🐛 Bug Fixes

- Consistently verify names when creating/moving files/dirs [[#514](https://github.com/opencloud-eu/reva/pull/514)]

### 📦️ Dependencies

- chore(deps): bump github.com/prometheus/alertmanager from 0.30.1 to 0.31.1 [[#529](https://github.com/opencloud-eu/reva/pull/529)]
- chore(deps): bump go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc from 0.64.0 to 0.65.0 [[#528](https://github.com/opencloud-eu/reva/pull/528)]
- chore(deps): bump github.com/go-git/go-git/v5 from 5.13.2 to 5.16.5 in the go_modules group across 1 directory [[#526](https://github.com/opencloud-eu/reva/pull/526)]
- chore(deps): bump github.com/samber/slog-zerolog/v2 from 2.9.0 to 2.9.1 [[#518](https://github.com/opencloud-eu/reva/pull/518)]

## [2.42.3](https://github.com/opencloud-eu/reva/releases/tag/v2.42.3) - 2026-02-05

### ❤️ Thanks to all contributors! ❤️

@rhafer

### 🔒 Security

- fix(authscope): Fix parent check [[#521](https://github.com/opencloud-eu/reva/pull/521)]

## [2.42.2](https://github.com/opencloud-eu/reva/releases/tag/v2.42.2) - 2026-02-05

### ❤️ Thanks to all contributors! ❤️

@ScharfViktor, @aduffeck, @rhafer

### 🔒 Security

- Public scope fix [[#519](https://github.com/opencloud-eu/reva/pull/519)]

### 📦️ Dependencies

- chore(deps): bump github.com/onsi/gomega from 1.39.0 to 1.39.1 [[#517](https://github.com/opencloud-eu/reva/pull/517)]
- chore(deps): bump go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc from 1.39.0 to 1.40.0 [[#516](https://github.com/opencloud-eu/reva/pull/516)]
- chore(deps): bump github.com/golang-jwt/jwt/v5 from 5.3.0 to 5.3.1 [[#512](https://github.com/opencloud-eu/reva/pull/512)]
- chore(deps): bump github.com/nats-io/nats-server/v2 from 2.12.3 to 2.12.4 [[#508](https://github.com/opencloud-eu/reva/pull/508)]

## [2.42.1](https://github.com/opencloud-eu/reva/releases/tag/v2.42.1) - 2026-01-28

### ❤️ Thanks to all contributors! ❤️

@aduffeck

### 🐛 Bug Fixes

- Apply changed TTL settings to existing buckets [[#509](https://github.com/opencloud-eu/reva/pull/509)]

## [2.42.0](https://github.com/opencloud-eu/reva/releases/tag/v2.42.0) - 2026-01-26

### ❤️ Thanks to all contributors! ❤️

@aduffeck, @butonic, @fschade, @rhafer, @saw-jan

### 🐛 Bug Fixes

- Handle files still being processed during download/copy [[#507](https://github.com/opencloud-eu/reva/pull/507)]
- Reduce CPU and memory usage [[#490](https://github.com/opencloud-eu/reva/pull/490)]
- fix(watchfs): Don't cache old id if a copy is detected [[#491](https://github.com/opencloud-eu/reva/pull/491)]
- log correct line in tus log wrapper [[#460](https://github.com/opencloud-eu/reva/pull/460)]
- skip assimilations if root is reached [[#463](https://github.com/opencloud-eu/reva/pull/463)]

### 📈 Enhancement

- add tls support for nats connections [[#466](https://github.com/opencloud-eu/reva/pull/466)]

### 📦️ Dependencies

- chore(deps): bump github.com/segmentio/kafka-go from 0.4.49 to 0.4.50 [[#500](https://github.com/opencloud-eu/reva/pull/500)]
- chore(deps): bump github.com/prometheus/alertmanager from 0.30.0 to 0.30.1 [[#499](https://github.com/opencloud-eu/reva/pull/499)]
- chore(deps): bump github.com/minio/minio-go/v7 from 7.0.97 to 7.0.98 [[#498](https://github.com/opencloud-eu/reva/pull/498)]
- chore(deps): bump github.com/go-chi/chi/v5 from 5.2.3 to 5.2.4 [[#496](https://github.com/opencloud-eu/reva/pull/496)]
- chore(deps): bump golang.org/x/crypto from 0.46.0 to 0.47.0 [[#494](https://github.com/opencloud-eu/reva/pull/494)]
- chore(deps): bump golang.org/x/term from 0.38.0 to 0.39.0 [[#492](https://github.com/opencloud-eu/reva/pull/492)]
- chore(deps): bump github.com/onsi/ginkgo/v2 from 2.27.3 to 2.27.5 [[#493](https://github.com/opencloud-eu/reva/pull/493)]
- chore(deps): bump golang.org/x/sys from 0.39.0 to 0.40.0 [[#488](https://github.com/opencloud-eu/reva/pull/488)]
- chore(deps): bump github.com/onsi/gomega from 1.38.3 to 1.39.0 [[#489](https://github.com/opencloud-eu/reva/pull/489)]
- chore(deps): bump github.com/onsi/ginkgo/v2 from 2.27.2 to 2.27.3 [[#486](https://github.com/opencloud-eu/reva/pull/486)]
- chore(deps): bump github.com/nats-io/nats.go from 1.47.0 to 1.48.0 [[#485](https://github.com/opencloud-eu/reva/pull/485)]
- chore(deps): bump github.com/BurntSushi/toml from 1.5.0 to 1.6.0 [[#484](https://github.com/opencloud-eu/reva/pull/484)]
- chore(deps): bump github.com/onsi/gomega from 1.38.2 to 1.38.3 [[#483](https://github.com/opencloud-eu/reva/pull/483)]
- chore(deps): bump google.golang.org/grpc from 1.77.0 to 1.78.0 [[#480](https://github.com/opencloud-eu/reva/pull/480)]
- chore(deps): bump google.golang.org/protobuf from 1.36.10 to 1.36.11 [[#481](https://github.com/opencloud-eu/reva/pull/481)]
- chore(deps): bump golang.org/x/oauth2 from 0.33.0 to 0.34.0 [[#478](https://github.com/opencloud-eu/reva/pull/478)]
- chore(deps): bump github.com/nats-io/nats-server/v2 from 2.12.2 to 2.12.3 [[#479](https://github.com/opencloud-eu/reva/pull/479)]
- chore(deps): bump go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc from 1.38.0 to 1.39.0 [[#476](https://github.com/opencloud-eu/reva/pull/476)]
- chore(deps): bump github.com/ceph/go-ceph from 0.36.0 to 0.37.0 [[#475](https://github.com/opencloud-eu/reva/pull/475)]
- chore(deps): bump go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc from 0.63.0 to 0.64.0 [[#474](https://github.com/opencloud-eu/reva/pull/474)]
- chore(deps): bump github.com/mattn/go-sqlite3 from 1.14.32 to 1.14.33 [[#473](https://github.com/opencloud-eu/reva/pull/473)]
- chore(deps): bump github.com/go-playground/validator/v10 from 10.28.0 to 10.30.0 [[#469](https://github.com/opencloud-eu/reva/pull/469)]
- chore(deps): bump github.com/prometheus/alertmanager from 0.29.0 to 0.30.0 [[#468](https://github.com/opencloud-eu/reva/pull/468)]
- chore(deps): bump golang.org/x/sys from 0.38.0 to 0.39.0 [[#467](https://github.com/opencloud-eu/reva/pull/467)]
- chore(deps): bump go.etcd.io/etcd/client/v3 from 3.6.6 to 3.6.7 [[#464](https://github.com/opencloud-eu/reva/pull/464)]
- chore(deps): bump golang.org/x/sync from 0.18.0 to 0.19.0 [[#453](https://github.com/opencloud-eu/reva/pull/453)]
- chore(deps): bump go.opentelemetry.io/otel/trace from 1.38.0 to 1.39.0 [[#452](https://github.com/opencloud-eu/reva/pull/452)]

## [2.41.0](https://github.com/opencloud-eu/reva/releases/tag/v2.41.0) - 2025-12-15

### ❤️ Thanks to all contributors! ❤️

@aduffeck, @anon-pradip, @butonic, @prashant-gurung899

### 📈 Enhancement

- Write mtime from filesystem to metadata to preven re-assimilation [[#457](https://github.com/opencloud-eu/reva/pull/457)]
- introduce Natswatcher [[#449](https://github.com/opencloud-eu/reva/pull/449)]

### 🐛 Bug Fixes

- Do not log EOF as error, it is expected behavior when reading empty dirs [[#454](https://github.com/opencloud-eu/reva/pull/454)]

## [2.40.1](https://github.com/opencloud-eu/reva/releases/tag/v2.40.1) - 2025-11-28

### ❤️ Thanks to all contributors! ❤️

@butonic, @rhafer

### 🐛 Bug Fixes

- ocm fixes [[#444](https://github.com/opencloud-eu/reva/pull/444)]
- fix(ocm): Fix userids sent, when accepting an ocm invite [[#442](https://github.com/opencloud-eu/reva/pull/442)]

## [2.40.0](https://github.com/opencloud-eu/reva/releases/tag/v2.40.0) - 2025-11-27

### ❤️ Thanks to all contributors! ❤️

@MahdiBaghbani, @aduffeck, @butonic, @dragonchaser, @rhafer

### 📈 Enhancement

- feat(ocm): add wayf specific /discover and /federations endpoints to sciencemesh package [[#393](https://github.com/opencloud-eu/reva/pull/393)]
- add ConsumerOptions [[#205](https://github.com/opencloud-eu/reva/pull/205)]

### 🐛 Bug Fixes

- fix(ocm): OCM Specification Compliance [[#434](https://github.com/opencloud-eu/reva/pull/434)]
- more objectguid endianess swapping [[#435](https://github.com/opencloud-eu/reva/pull/435)]
- fix(watchfs): upload to a revision if a file was touched during postprocessing [[#426](https://github.com/opencloud-eu/reva/pull/426)]

### 📦️ Dependencies

- chore(deps): bump go.etcd.io/etcd/client/v3 from 3.6.5 to 3.6.6 [[#441](https://github.com/opencloud-eu/reva/pull/441)]
- chore(deps): bump github.com/nats-io/nats-server/v2 from 2.12.1 to 2.12.2 [[#440](https://github.com/opencloud-eu/reva/pull/440)]
- chore(deps): bump google.golang.org/grpc from 1.76.0 to 1.77.0 [[#433](https://github.com/opencloud-eu/reva/pull/433)]
- chore(deps): bump golang.org/x/crypto from 0.43.0 to 0.45.0 in the go_modules group across 1 directory [[#425](https://github.com/opencloud-eu/reva/pull/425)]

## [2.39.3](https://github.com/opencloud-eu/reva/releases/tag/v2.39.3) - 2025-11-25

### ❤️ Thanks to all contributors! ❤️

@AlexAndBear, @ScharfViktor, @butonic, @dragonchaser, @dragotin, @rhafer

### 🐛 Bug Fixes

- handle objectguid endianness [[#431](https://github.com/opencloud-eu/reva/pull/431)]
- reap children [[#432](https://github.com/opencloud-eu/reva/pull/432)]
- fix(posixfs): Only copy user.oc xattrs in blobstore.Upload [[#430](https://github.com/opencloud-eu/reva/pull/430)]
- fix: restore revision after negative post-processing outcome [[#424](https://github.com/opencloud-eu/reva/pull/424)]
- Prevent space admin from listing other tennants spaces [[#412](https://github.com/opencloud-eu/reva/pull/412)]

### 📚 Documentation

- change link it testing docs [[#420](https://github.com/opencloud-eu/reva/pull/420)]

### 📦️ Dependencies

- chore(deps): bump github.com/coreos/go-oidc/v3 from 3.16.0 to 3.17.0 [[#429](https://github.com/opencloud-eu/reva/pull/429)]
- chore(deps): bump golang.org/x/oauth2 from 0.32.0 to 0.33.0 [[#417](https://github.com/opencloud-eu/reva/pull/417)]
- chore(deps): bump golang.org/x/crypto from 0.43.0 to 0.44.0 [[#423](https://github.com/opencloud-eu/reva/pull/423)]
- chore(deps): bump github.com/google/renameio/v2 from 2.0.0 to 2.0.1 [[#422](https://github.com/opencloud-eu/reva/pull/422)]
- chore(deps): bump golang.org/x/sys from 0.37.0 to 0.38.0 [[#410](https://github.com/opencloud-eu/reva/pull/410)]

## [2.39.2](https://github.com/opencloud-eu/reva/releases/tag/v2.39.2) - 2025-11-12

### ❤️ Thanks to all contributors! ❤️

@JammingBen, @butonic, @micbar, @rhafer

### 🐛 Bug Fixes

- fix: signed URLs containing a hash [[#415](https://github.com/opencloud-eu/reva/pull/415)]
- fix metadata locking [[#411](https://github.com/opencloud-eu/reva/pull/411)]
- fix: isTemporary() check for absolute paths [[#406](https://github.com/opencloud-eu/reva/pull/406)]

### 📦️ Dependencies

- chore(deps): bump golang.org/x/sync from 0.17.0 to 0.18.0 [[#413](https://github.com/opencloud-eu/reva/pull/413)]
- chore(deps): bump github.com/nats-io/nats-server/v2 from 2.12.0 to 2.12.1 [[#409](https://github.com/opencloud-eu/reva/pull/409)]
- chore(deps): bump github.com/prometheus/alertmanager from 0.28.1 to 0.29.0 [[#408](https://github.com/opencloud-eu/reva/pull/408)]
- chore(deps): bump github.com/minio/minio-go/v7 from 7.0.95 to 7.0.97 [[#407](https://github.com/opencloud-eu/reva/pull/407)]
- chore(deps): bump github.com/ceph/go-ceph from 0.35.0 to 0.36.0 [[#404](https://github.com/opencloud-eu/reva/pull/404)]
- chore(deps): bump github.com/gomodule/redigo from 1.9.2 to 1.9.3 [[#405](https://github.com/opencloud-eu/reva/pull/405)]
- chore(deps): bump github.com/onsi/ginkgo/v2 from 2.26.0 to 2.27.2 [[#402](https://github.com/opencloud-eu/reva/pull/402)]
- chore(deps): bump golang.org/x/crypto from 0.42.0 to 0.43.0 [[#401](https://github.com/opencloud-eu/reva/pull/401)]
- chore(deps): bump github.com/shamaton/msgpack/v2 from 2.3.1 to 2.4.0 [[#396](https://github.com/opencloud-eu/reva/pull/396)]
- chore(deps): bump github.com/nats-io/nats.go from 1.46.1 to 1.47.0 [[#395](https://github.com/opencloud-eu/reva/pull/395)]
- chore(deps): bump github.com/gofrs/flock from 0.12.1 to 0.13.0 [[#390](https://github.com/opencloud-eu/reva/pull/390)]

## [2.39.1](https://github.com/opencloud-eu/reva/releases/tag/v2.39.1) - 2025-10-27

### ❤️ Thanks to all contributors! ❤️

@AlexAndBear, @MahdiBaghbani, @fschade

### 📦️ Dependencies

- chore(deps): bump golang.org/x/oauth2 from 0.31.0 to 0.32.0 [[#392](https://github.com/opencloud-eu/reva/pull/392)]
- chore(deps): bump golang.org/x/text from 0.29.0 to 0.30.0 [[#389](https://github.com/opencloud-eu/reva/pull/389)]
- chore(deps): bump golang.org/x/term from 0.35.0 to 0.36.0 [[#375](https://github.com/opencloud-eu/reva/pull/375)]
- chore(deps): bump google.golang.org/grpc from 1.75.1 to 1.76.0 [[#373](https://github.com/opencloud-eu/reva/pull/373)]

## [2.39.0](https://github.com/opencloud-eu/reva/releases/tag/v2.39.0) - 2025-10-13

### ❤️ Thanks to all contributors! ❤️

@AlexAndBear, @aduffeck, @cheneyveron, @micbar, @rhafer

### ✨ Features

- feat(multi-tenancy): Introduce global config flag [[#360](https://github.com/opencloud-eu/reva/pull/360)]

### 📈 Enhancement

- Store tenant id as an attribute on Spaces [[#372](https://github.com/opencloud-eu/reva/pull/372)]
- chore: add CheckForUpdates capability [[#357](https://github.com/opencloud-eu/reva/pull/357)]

### 🐛 Bug Fixes

- Allow users service to work without groups in LDAP [[#374](https://github.com/opencloud-eu/reva/pull/374)]
- Support multiple lockfile paths while posixfs transitions to new scheme [[#363](https://github.com/opencloud-eu/reva/pull/363)]
- fix: Use hash if filename too long during assimilate [[#352](https://github.com/opencloud-eu/reva/pull/352)]
- fix: make MacOS Finder happy [[#354](https://github.com/opencloud-eu/reva/pull/354)]

### 📦️ Dependencies

- chore(deps): bump github.com/coreos/go-oidc/v3 from 3.15.0 to 3.16.0 [[#371](https://github.com/opencloud-eu/reva/pull/371)]
- chore(deps): bump github.com/go-playground/validator/v10 from 10.27.0 to 10.28.0 [[#370](https://github.com/opencloud-eu/reva/pull/370)]
- chore(deps): bump github.com/onsi/ginkgo/v2 from 2.25.3 to 2.26.0 [[#369](https://github.com/opencloud-eu/reva/pull/369)]
- chore(deps): bump google.golang.org/protobuf from 1.36.9 to 1.36.10 [[#368](https://github.com/opencloud-eu/reva/pull/368)]
- chore(deps): bump github.com/go-ldap/ldap/v3 from 3.4.11 to 3.4.12 [[#367](https://github.com/opencloud-eu/reva/pull/367)]
- chore(deps): bump github.com/nats-io/nats.go from 1.46.0 to 1.46.1 [[#366](https://github.com/opencloud-eu/reva/pull/366)]
- Bump github.com/nats-io/nats-server/v2 from 2.11.9 to 2.12.0 [[#365](https://github.com/opencloud-eu/reva/pull/365)]
- Bump golang.org/x/crypto from 0.41.0 to 0.42.0 [[#361](https://github.com/opencloud-eu/reva/pull/361)]
- Bump go.etcd.io/etcd/client/v3 from 3.6.4 to 3.6.5 [[#362](https://github.com/opencloud-eu/reva/pull/362)]
- Bump github.com/go-chi/chi/v5 from 5.2.2 to 5.2.3 [[#358](https://github.com/opencloud-eu/reva/pull/358)]
- Bump google.golang.org/grpc from 1.75.0 to 1.75.1 [[#359](https://github.com/opencloud-eu/reva/pull/359)]
- Bump github.com/nats-io/nats.go from 1.45.0 to 1.46.0 [[#356](https://github.com/opencloud-eu/reva/pull/356)]
- Bump google.golang.org/protobuf from 1.36.8 to 1.36.9 [[#355](https://github.com/opencloud-eu/reva/pull/355)]
- Bump github.com/prometheus/client_golang from 1.23.0 to 1.23.2 [[#349](https://github.com/opencloud-eu/reva/pull/349)]
- Bump github.com/onsi/ginkgo/v2 from 2.25.2 to 2.25.3 [[#348](https://github.com/opencloud-eu/reva/pull/348)]

## [2.38.0](https://github.com/opencloud-eu/reva/releases/tag/v2.38.0) - 2025-09-18

### ❤️ Thanks to all contributors! ❤️

@butonic, @individual-it, @prashant-gurung899, @rhafer

### 🐛 Bug Fixes

- Fix graceful shutdown [[#326](https://github.com/opencloud-eu/reva/pull/326)]

### 📈 Enhancement

- users: Multi-Tenancy enhancements [[#339](https://github.com/opencloud-eu/reva/pull/339)]
- feat: tracing instrumentation of for users and groups services [[#330](https://github.com/opencloud-eu/reva/pull/330)]

### 📚 Documentation

- delete outdated run instructions [[#334](https://github.com/opencloud-eu/reva/pull/334)]
- update obsolete branch name and delete version schema [[#333](https://github.com/opencloud-eu/reva/pull/333)]
- fix references to drone [[#332](https://github.com/opencloud-eu/reva/pull/332)]
- delete wrong references to the docs [[#331](https://github.com/opencloud-eu/reva/pull/331)]

### 📦️ Dependencies

- Bump golang.org/x/term from 0.34.0 to 0.35.0 [[#347](https://github.com/opencloud-eu/reva/pull/347)]
- Bump golang.org/x/oauth2 from 0.30.0 to 0.31.0 [[#346](https://github.com/opencloud-eu/reva/pull/346)]
- Bump go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc from 0.62.0 to 0.63.0 [[#344](https://github.com/opencloud-eu/reva/pull/344)]
- Bump github.com/nats-io/nats-server/v2 from 2.11.8 to 2.11.9 [[#343](https://github.com/opencloud-eu/reva/pull/343)]
- Bump github.com/shamaton/msgpack/v2 from 2.2.3 to 2.3.1 [[#342](https://github.com/opencloud-eu/reva/pull/342)]
- Bump golang.org/x/text from 0.28.0 to 0.29.0 [[#341](https://github.com/opencloud-eu/reva/pull/341)]
- Bump github.com/nats-io/nats-server/v2 from 2.11.6 to 2.11.8 [[#340](https://github.com/opencloud-eu/reva/pull/340)]
- Bump github.com/stretchr/testify from 1.10.0 to 1.11.1 [[#338](https://github.com/opencloud-eu/reva/pull/338)]
- Bump go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc from 1.37.0 to 1.38.0 [[#336](https://github.com/opencloud-eu/reva/pull/336)]
- Bump github.com/beevik/etree from 1.5.1 to 1.6.0 [[#328](https://github.com/opencloud-eu/reva/pull/328)]

## [2.37.0](https://github.com/opencloud-eu/reva/releases/tag/v2.37.0) - 2025-09-01

### ❤️ Thanks to all contributors! ❤️

@aduffeck, @dragonchaser, @individual-it, @rhafer, @tammi-23

### ✨ Features

- add UserSoftDelete events [[#317](https://github.com/opencloud-eu/reva/pull/317)]

### 🐛 Bug Fixes

- fix(posixfs): Ignore Events for Spaceroots [[#310](https://github.com/opencloud-eu/reva/pull/310)]
- Only send TrashbinPurged if there is no key [[#305](https://github.com/opencloud-eu/reva/pull/305)]

### 📦️ Dependencies

- Bump github.com/onsi/ginkgo/v2 from 2.25.1 to 2.25.2 [[#327](https://github.com/opencloud-eu/reva/pull/327)]
- Bump github.com/onsi/gomega from 1.38.0 to 1.38.2 [[#325](https://github.com/opencloud-eu/reva/pull/325)]
- Bump github.com/segmentio/kafka-go from 0.4.48 to 0.4.49 [[#323](https://github.com/opencloud-eu/reva/pull/323)]
- Bump github.com/hashicorp/go-plugin from 1.6.3 to 1.7.0 [[#321](https://github.com/opencloud-eu/reva/pull/321)]
- Bump github.com/prometheus/client_golang from 1.22.0 to 1.23.0 [[#320](https://github.com/opencloud-eu/reva/pull/320)]
- Bump google.golang.org/protobuf from 1.36.7 to 1.36.8 [[#319](https://github.com/opencloud-eu/reva/pull/319)]
- Bump github.com/coreos/go-oidc/v3 from 3.14.1 to 3.15.0 [[#318](https://github.com/opencloud-eu/reva/pull/318)]
- Bump github.com/nats-io/nats.go from 1.44.0 to 1.45.0 [[#316](https://github.com/opencloud-eu/reva/pull/316)]
- Bump google.golang.org/grpc from 1.74.0 to 1.75.0 [[#315](https://github.com/opencloud-eu/reva/pull/315)]
- Bump github.com/mattn/go-sqlite3 from 1.14.28 to 1.14.32 [[#314](https://github.com/opencloud-eu/reva/pull/314)]
- Bump github.com/emvi/iso-639-1 from 1.1.0 to 1.1.1 [[#313](https://github.com/opencloud-eu/reva/pull/313)]
- Bump github.com/golang-jwt/jwt/v5 from 5.2.3 to 5.3.0 [[#312](https://github.com/opencloud-eu/reva/pull/312)]
- Bump github.com/onsi/ginkgo/v2 from 2.23.4 to 2.24.0 [[#311](https://github.com/opencloud-eu/reva/pull/311)]
- Bump github.com/ceph/go-ceph from 0.34.0 to 0.35.0 [[#307](https://github.com/opencloud-eu/reva/pull/307)]
- Bump google.golang.org/protobuf from 1.36.6 to 1.36.7 [[#301](https://github.com/opencloud-eu/reva/pull/301)]
- Bump golang.org/x/crypto from 0.40.0 to 0.41.0 [[#303](https://github.com/opencloud-eu/reva/pull/303)]
- Bump github.com/nats-io/nats.go from 1.43.0 to 1.44.0 [[#302](https://github.com/opencloud-eu/reva/pull/302)]
- Bump go.etcd.io/etcd/client/v3 from 3.6.2 to 3.6.4 [[#300](https://github.com/opencloud-eu/reva/pull/300)]
- Bump github.com/onsi/gomega from 1.37.0 to 1.38.0 [[#291](https://github.com/opencloud-eu/reva/pull/291)]
- Bump github.com/minio/minio-go/v7 from 7.0.94 to 7.0.95 [[#290](https://github.com/opencloud-eu/reva/pull/290)]

## [2.36.0](https://github.com/opencloud-eu/reva/releases/tag/v2.36.0) - 2025-08-11

### ❤️ Thanks to all contributors! ❤️

@aduffeck, @dragonchaser

### ✨ Features

- add tenant check for shares [[#295](https://github.com/opencloud-eu/reva/pull/295)]

### 🐛 Bug Fixes

- Check storage for writability and xattrs support during startup [[#296](https://github.com/opencloud-eu/reva/pull/296)]
- Do not assimilate irregular files [[#294](https://github.com/opencloud-eu/reva/pull/294)]
- Only scan dirty directories when recursing [[#292](https://github.com/opencloud-eu/reva/pull/292)]

### 📈 Enhancement

- Filter users by tenant id [[#297](https://github.com/opencloud-eu/reva/pull/297)]

## [2.35.0](https://github.com/opencloud-eu/reva/releases/tag/v2.35.0) - 2025-07-21

### ❤️ Thanks to all contributors! ❤️

@aduffeck, @dragonchaser, @individual-it, @rhafer

### 🐛 Bug Fixes

- Do not leave .trashinfo files behind when restoring items [[#289](https://github.com/opencloud-eu/reva/pull/289)]
- log middleware: Implement Unwrap() method [[#285](https://github.com/opencloud-eu/reva/pull/285)]
- Fix read permissions crash [[#272](https://github.com/opencloud-eu/reva/pull/272)]

### 📈 Enhancement

- Add a raw package for directly consuming nats events [[#270](https://github.com/opencloud-eu/reva/pull/270)]
- Set 'oc:downloadURL' WebDAV property for "normal" files [[#271](https://github.com/opencloud-eu/reva/pull/271)]

### 📦️ Dependencies

- Bump google.golang.org/grpc from 1.73.0 to 1.74.0 [[#286](https://github.com/opencloud-eu/reva/pull/286)]
- Bump github.com/golang-jwt/jwt/v5 from 5.2.2 to 5.2.3 [[#283](https://github.com/opencloud-eu/reva/pull/283)]
- Bump go.etcd.io/etcd/client/v3 from 3.6.1 to 3.6.2 [[#281](https://github.com/opencloud-eu/reva/pull/281)]
- Bump golang.org/x/crypto from 0.39.0 to 0.40.0 [[#278](https://github.com/opencloud-eu/reva/pull/278)]
- Bump golang.org/x/sys from 0.33.0 to 0.34.0 [[#275](https://github.com/opencloud-eu/reva/pull/275)]
- Bump golang.org/x/sync from 0.15.0 to 0.16.0 [[#274](https://github.com/opencloud-eu/reva/pull/274)]
- Bump github.com/go-playground/validator/v10 from 10.26.0 to 10.27.0 [[#269](https://github.com/opencloud-eu/reva/pull/269)]
- Bump github.com/nats-io/nats-server/v2 from 2.11.5 to 2.11.6 [[#267](https://github.com/opencloud-eu/reva/pull/267)]
- Bump github.com/pkg/xattr from 0.4.11 to 0.4.12 [[#265](https://github.com/opencloud-eu/reva/pull/265)]

## [2.34.0](https://github.com/opencloud-eu/reva/releases/tag/v2.34.0) - 2025-06-27

### ❤️ Thanks to all contributors! ❤️

@aduffeck, @dragonchaser, @individual-it, @micbar, @rhafer

### ✨ Features

- feat: indicate if file has preview [[#214](https://github.com/opencloud-eu/reva/pull/214)]
- Add pending tasks to metrics endpoint [[#252](https://github.com/opencloud-eu/reva/pull/252)]
- Add rudimentary metrics for posixfs [[#251](https://github.com/opencloud-eu/reva/pull/251)]

### 🐛 Bug Fixes

- Use the parent to find the space id of items to be assimilated [[#255](https://github.com/opencloud-eu/reva/pull/255)]
- Do not try to read attributes from nodes with empty internal paths [[#257](https://github.com/opencloud-eu/reva/pull/257)]
- Fix handling of webdav write locks [[#233](https://github.com/opencloud-eu/reva/pull/233)]

### 📦️ Dependencies

- Bump go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc from 1.36.0 to 1.37.0 [[#263](https://github.com/opencloud-eu/reva/pull/263)]
- Bump github.com/nats-io/nats-server/v2 from 2.11.4 to 2.11.5 [[#262](https://github.com/opencloud-eu/reva/pull/262)]
- Bump go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc from 0.61.0 to 0.62.0 [[#259](https://github.com/opencloud-eu/reva/pull/259)]
- Bump github.com/go-chi/chi/v5 from 5.2.1 to 5.2.2 in the go_modules group [[#254](https://github.com/opencloud-eu/reva/pull/254)]
- Bump github.com/minio/minio-go/v7 from 7.0.93 to 7.0.94 [[#253](https://github.com/opencloud-eu/reva/pull/253)]
- Bump go.etcd.io/etcd/client/v3 from 3.6.0 to 3.6.1 [[#245](https://github.com/opencloud-eu/reva/pull/245)]
- Bump github.com/go-sql-driver/mysql from 1.9.2 to 1.9.3 [[#249](https://github.com/opencloud-eu/reva/pull/249)]
- Bump google.golang.org/grpc from 1.72.2 to 1.73.0 [[#243](https://github.com/opencloud-eu/reva/pull/243)]
- Bump github.com/minio/minio-go/v7 from 7.0.92 to 7.0.93 [[#244](https://github.com/opencloud-eu/reva/pull/244)]
- Bump github.com/cloudflare/circl from 1.3.7 to 1.6.1 in the go_modules group [[#239](https://github.com/opencloud-eu/reva/pull/239)]
- Bump github.com/ceph/go-ceph from 0.33.0 to 0.34.0 [[#241](https://github.com/opencloud-eu/reva/pull/241)]

## [2.33.1](https://github.com/opencloud-eu/reva/releases/tag/v2.33.1) - 2025-06-10

### ❤️ Thanks to all contributors! ❤️

@aduffeck, @rhafer

### 🐛 Bug Fixes

- Fix posixfs id cache after failed renames on disk [[#229](https://github.com/opencloud-eu/reva/pull/229)]
- Fix deadlock while copying metadata to CURRENT file [[#228](https://github.com/opencloud-eu/reva/pull/228)]

### 📦️ Dependencies

- Bump golang.org/x/crypto from 0.38.0 to 0.39.0 [[#236](https://github.com/opencloud-eu/reva/pull/236)]
- Bump github.com/pkg/xattr from 0.4.10 to 0.4.11 [[#237](https://github.com/opencloud-eu/reva/pull/237)]
- Bump golang.org/x/sync from 0.14.0 to 0.15.0 [[#235](https://github.com/opencloud-eu/reva/pull/235)]
- Bump golang.org/x/text from 0.25.0 to 0.26.0 [[#234](https://github.com/opencloud-eu/reva/pull/234)]
- Bump github.com/nats-io/nats.go from 1.42.0 to 1.43.0 [[#232](https://github.com/opencloud-eu/reva/pull/232)]
- Bump github.com/nats-io/nats-server/v2 from 2.11.3 to 2.11.4 [[#231](https://github.com/opencloud-eu/reva/pull/231)]
- Bump go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc from 1.35.0 to 1.36.0 [[#225](https://github.com/opencloud-eu/reva/pull/225)]
- Bump github.com/nats-io/nats.go from 1.41.2 to 1.42.0 [[#226](https://github.com/opencloud-eu/reva/pull/226)]
- Bump google.golang.org/grpc from 1.72.1 to 1.72.2 [[#224](https://github.com/opencloud-eu/reva/pull/224)]
- Bump github.com/mattn/go-sqlite3 from 1.14.27 to 1.14.28 [[#223](https://github.com/opencloud-eu/reva/pull/223)]
- Bump go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc from 0.60.0 to 0.61.0 [[#222](https://github.com/opencloud-eu/reva/pull/222)]
- Bump google.golang.org/grpc from 1.72.0 to 1.72.1 [[#220](https://github.com/opencloud-eu/reva/pull/220)]
- Bump go.etcd.io/etcd/client/v3 from 3.5.20 to 3.6.0 [[#219](https://github.com/opencloud-eu/reva/pull/219)]
- Bump github.com/nats-io/nats-server/v2 from 2.11.1 to 2.11.3 [[#204](https://github.com/opencloud-eu/reva/pull/204)]
- Bump github.com/minio/minio-go/v7 from 7.0.89 to 7.0.92 [[#218](https://github.com/opencloud-eu/reva/pull/218)]
- Bump github.com/aws/aws-sdk-go from 1.55.6 to 1.55.7 [[#215](https://github.com/opencloud-eu/reva/pull/215)]

## [2.33.0](https://github.com/opencloud-eu/reva/releases/tag/v2.33.0) - 2025-05-19

### ❤️ Thanks to all contributors! ❤️

@aduffeck, @rhafer

### 📈 Enhancement

- Add ParentID to events so it's available to the consumer [[#210](https://github.com/opencloud-eu/reva/pull/210)]

### 🐛 Bug Fixes

- Abort when the space root has already been created. [[#199](https://github.com/opencloud-eu/reva/pull/199)]
- Do not choke when one of the directory entries can't be read [[#196](https://github.com/opencloud-eu/reva/pull/196)]

### 📦️ Dependencies

- Bump github.com/segmentio/kafka-go from 0.4.47 to 0.4.48 [[#213](https://github.com/opencloud-eu/reva/pull/213)]
- Bump golang.org/x/term from 0.31.0 to 0.32.0 [[#211](https://github.com/opencloud-eu/reva/pull/211)]
- Bump golang.org/x/sys from 0.32.0 to 0.33.0 [[#209](https://github.com/opencloud-eu/reva/pull/209)]
- Bump golang.org/x/text from 0.24.0 to 0.25.0 [[#207](https://github.com/opencloud-eu/reva/pull/207)]
- Bump golang.org/x/oauth2 from 0.29.0 to 0.30.0 [[#206](https://github.com/opencloud-eu/reva/pull/206)]
- Bump github.com/beevik/etree from 1.5.0 to 1.5.1 [[#200](https://github.com/opencloud-eu/reva/pull/200)]
- Bump golang.org/x/oauth2 from 0.28.0 to 0.29.0 [[#201](https://github.com/opencloud-eu/reva/pull/201)]
- Bump github.com/onsi/gomega from 1.36.3 to 1.37.0 [[#194](https://github.com/opencloud-eu/reva/pull/194)]
- Bump github.com/onsi/ginkgo/v2 from 2.23.3 to 2.23.4 [[#198](https://github.com/opencloud-eu/reva/pull/198)]
- Bump github.com/go-ldap/ldap/v3 from 3.4.10 to 3.4.11 [[#195](https://github.com/opencloud-eu/reva/pull/195)]

## [2.32.0](https://github.com/opencloud-eu/reva/releases/tag/v2.32.0) - 2025-04-28

### ❤️ Thanks to all contributors! ❤️

@JammingBen, @aduffeck, @rhafer

### 🐛 Bug Fixes

- ocdav: Fix check for empty request body [[#188](https://github.com/opencloud-eu/reva/pull/188)]
- Fix space ids getting overwritten [[#178](https://github.com/opencloud-eu/reva/pull/178)]
- Improve performance and stabiity of assimilation [[#176](https://github.com/opencloud-eu/reva/pull/176)]
- Fix wrong blobsize attributes due to premature assimilation [[#172](https://github.com/opencloud-eu/reva/pull/172)]

### 📈 Enhancement

- Cephfs [[#180](https://github.com/opencloud-eu/reva/pull/180)]

### 📦️ Dependencies

- Bump google.golang.org/grpc from 1.71.1 to 1.72.0 [[#193](https://github.com/opencloud-eu/reva/pull/193)]
- Bump github.com/ceph/go-ceph from 0.32.0 to 0.33.0 [[#192](https://github.com/opencloud-eu/reva/pull/192)]
- Bump github.com/prometheus/client_golang from 1.21.1 to 1.22.0 [[#191](https://github.com/opencloud-eu/reva/pull/191)]
- Bump golang.org/x/sync from 0.12.0 to 0.13.0 [[#190](https://github.com/opencloud-eu/reva/pull/190)]
- Bump github.com/nats-io/nats.go from 1.41.1 to 1.41.2 [[#189](https://github.com/opencloud-eu/reva/pull/189)]
- Bump github.com/go-playground/validator/v10 from 10.25.0 to 10.26.0 [[#187](https://github.com/opencloud-eu/reva/pull/187)]
- Bump github.com/go-sql-driver/mysql from 1.9.1 to 1.9.2 [[#186](https://github.com/opencloud-eu/reva/pull/186)]
- Bump golang.org/x/net from 0.37.0 to 0.38.0 in the go_modules group [[#185](https://github.com/opencloud-eu/reva/pull/185)]
- Bump github.com/coreos/go-oidc/v3 from 3.13.0 to 3.14.1 [[#164](https://github.com/opencloud-eu/reva/pull/164)]
- Bump github.com/nats-io/nats-server/v2 from 2.11.0 to 2.11.1 in the go_modules group [[#182](https://github.com/opencloud-eu/reva/pull/182)]
- Bump golang.org/x/term from 0.30.0 to 0.31.0 [[#177](https://github.com/opencloud-eu/reva/pull/177)]
- Bump github.com/nats-io/nats.go from 1.41.0 to 1.41.1 [[#175](https://github.com/opencloud-eu/reva/pull/175)]
- Bump github.com/nats-io/nats.go from 1.39.1 to 1.41.0 [[#160](https://github.com/opencloud-eu/reva/pull/160)]

## [2.31.0](https://github.com/opencloud-eu/reva/releases/tag/v2.31.0) - 2025-04-07

### ❤️ Thanks to all contributors! ❤️

@JammingBen, @aduffeck, @individual-it, @openclouders

### ✨ Features

- revert: remove "edition" property [[#167](https://github.com/opencloud-eu/reva/pull/167)]

### 🐛 Bug Fixes

- Fix stale file metadata cache entries [[#166](https://github.com/opencloud-eu/reva/pull/166)]
- Do not send "delete" sses when items are moved [[#165](https://github.com/opencloud-eu/reva/pull/165)]

## [2.30.0](https://github.com/opencloud-eu/reva/releases/tag/v2.30.0) - 2025-04-04

### ❤️ Thanks to all contributors! ❤️

@aduffeck, @amrita-shrestha, @fschade, @rhafer

### 🐛 Bug Fixes

- Fix race condition when moving/restoring items in quick succession [[#158](https://github.com/opencloud-eu/reva/pull/158)]
- Fix handling collaborative moves [[#152](https://github.com/opencloud-eu/reva/pull/152)]
- Fix move races [[#150](https://github.com/opencloud-eu/reva/pull/150)]

### 📈 Enhancement

- Periodically log stats about inotify resources usage on the system [[#155](https://github.com/opencloud-eu/reva/pull/155)]
- Cache internal path and disabled flag [[#149](https://github.com/opencloud-eu/reva/pull/149)]
- enhancement(tus): Improve zerolog wrapper for slog [[#146](https://github.com/opencloud-eu/reva/pull/146)]

### 📦️ Dependencies

- Bump github.com/tus/tusd/v2 from 2.7.1 to 2.8.0 [[#159](https://github.com/opencloud-eu/reva/pull/159)]
- Bump github.com/mattn/go-sqlite3 from 1.14.24 to 1.14.27 [[#156](https://github.com/opencloud-eu/reva/pull/156)]
- Bump google.golang.org/grpc from 1.71.0 to 1.71.1 [[#154](https://github.com/opencloud-eu/reva/pull/154)]
- Bump github.com/minio/minio-go/v7 from 7.0.88 to 7.0.89 [[#151](https://github.com/opencloud-eu/reva/pull/151)]
- Bump google.golang.org/protobuf from 1.36.5 to 1.36.6 [[#142](https://github.com/opencloud-eu/reva/pull/142)]

## [2.29.1](https://github.com/opencloud-eu/reva/releases/tag/v2.29.1) - 2025-03-26

### ❤️ Thanks to all contributors! ❤️

@aduffeck, @amrita-shrestha

### 🐛 Bug Fixes

- Always try to get the blob id/size from the metadata [[#141](https://github.com/opencloud-eu/reva/pull/141)]

## [2.29.0](https://github.com/opencloud-eu/reva/releases/tag/v2.29.0) - 2025-03-26

### ❤️ Thanks to all contributors! ❤️

@JammingBen, @aduffeck, @amrita-shrestha, @butonic, @rhafer

### 🐛 Bug Fixes

- fix(appauth/jsoncs3) Avoid returing password hashes on API [[#139](https://github.com/opencloud-eu/reva/pull/139)]
- Make non-collaborative posix driver available on other OSes [[#132](https://github.com/opencloud-eu/reva/pull/132)]
- Fix moving lockfiles during moves [[#125](https://github.com/opencloud-eu/reva/pull/125)]
- Keep metadata lock files in .oc-nodes [[#120](https://github.com/opencloud-eu/reva/pull/120)]
- appauth/jsoncs3: Allow deletion using password hash [[#119](https://github.com/opencloud-eu/reva/pull/119)]
- Replace revisions with the exact same mtime [[#114](https://github.com/opencloud-eu/reva/pull/114)]
- Properly support disabling versioning [[#113](https://github.com/opencloud-eu/reva/pull/113)]
- Properly purge nodes depending on the storage type [[#108](https://github.com/opencloud-eu/reva/pull/108)]
- Fix traversing thrash items [[#106](https://github.com/opencloud-eu/reva/pull/106)]

### 📈 Enhancement

- New "jsoncs3" backend for app token storage [[#112](https://github.com/opencloud-eu/reva/pull/112)]

### 📦️ Dependencies

- Bump github.com/rs/zerolog from 1.33.0 to 1.34.0 [[#137](https://github.com/opencloud-eu/reva/pull/137)]
- Bump github.com/onsi/gomega from 1.36.2 to 1.36.3 [[#134](https://github.com/opencloud-eu/reva/pull/134)]
- Bump github.com/BurntSushi/toml from 1.4.0 to 1.5.0 [[#133](https://github.com/opencloud-eu/reva/pull/133)]
- Bump github.com/go-sql-driver/mysql from 1.9.0 to 1.9.1 [[#128](https://github.com/opencloud-eu/reva/pull/128)]
- Bump go.etcd.io/etcd/client/v3 from 3.5.19 to 3.5.20 [[#127](https://github.com/opencloud-eu/reva/pull/127)]
- Bump github.com/golang-jwt/jwt/v5 from 5.2.1 to 5.2.2 in the go_modules group [[#126](https://github.com/opencloud-eu/reva/pull/126)]
- Bump github.com/nats-io/nats-server/v2 from 2.10.26 to 2.11.0 [[#122](https://github.com/opencloud-eu/reva/pull/122)]
- Bump github.com/onsi/ginkgo/v2 from 2.23.1 to 2.23.2 [[#121](https://github.com/opencloud-eu/reva/pull/121)]
- Bump github.com/cheggaaa/pb/v3 from 3.1.6 to 3.1.7 [[#117](https://github.com/opencloud-eu/reva/pull/117)]
- Bump github.com/onsi/ginkgo/v2 from 2.23.0 to 2.23.1 [[#116](https://github.com/opencloud-eu/reva/pull/116)]
- Bump github.com/minio/minio-go/v7 from 7.0.87 to 7.0.88 [[#111](https://github.com/opencloud-eu/reva/pull/111)]
- Bump github.com/opencloud-eu/opencloud from 1.0.0 to 1.1.0 [[#110](https://github.com/opencloud-eu/reva/pull/110)]
- Bump github.com/shamaton/msgpack/v2 from 2.2.2 to 2.2.3 [[#103](https://github.com/opencloud-eu/reva/pull/103)]
- Bump github.com/coreos/go-oidc/v3 from 3.12.0 to 3.13.0 [[#104](https://github.com/opencloud-eu/reva/pull/104)]

## [2.28.0](https://github.com/opencloud-eu/reva/releases/tag/v2.28.0) - 2025-03-17

### ❤️ Thanks to all contributors! ❤️

@S-Panta, @aduffeck, @butonic, @kulmann, @micbar, @rhafer

### 📚 Documentation

- feat: add ready release go [[#101](https://github.com/opencloud-eu/reva/pull/101)]

### 🐛 Bug Fixes

- Use lowercase space aliases by default [[#95](https://github.com/opencloud-eu/reva/pull/95)]
- Trash fixes [[#96](https://github.com/opencloud-eu/reva/pull/96)]
- Handle invalid restore requests [[#94](https://github.com/opencloud-eu/reva/pull/94)]
- Warmup the id cache for restored folder [[#93](https://github.com/opencloud-eu/reva/pull/93)]
- Make sure to cleanup properly after tests [[#90](https://github.com/opencloud-eu/reva/pull/90)]
- Handle moved items properly, be more robust during assimilation [[#88](https://github.com/opencloud-eu/reva/pull/88)]
- Fix wrong entries in the space indexes in posixfs [[#77](https://github.com/opencloud-eu/reva/pull/77)]
- fix lint for golangci-lint v1.64.6 [[#83](https://github.com/opencloud-eu/reva/pull/83)]
- Make sure to return a node with a space root [[#82](https://github.com/opencloud-eu/reva/pull/82)]
- Fix mocks and drop bingo in favor of `go tool` [[#78](https://github.com/opencloud-eu/reva/pull/78)]
- always propagate size diff on trash restore [[#76](https://github.com/opencloud-eu/reva/pull/76)]
- Fix finding spaces while warming up the id cache [[#74](https://github.com/opencloud-eu/reva/pull/74)]
- posixfs: check trash permissions [[#67](https://github.com/opencloud-eu/reva/pull/67)]
- posixfs: fix cache warmup [[#68](https://github.com/opencloud-eu/reva/pull/68)]
- Properly clean up lockfiles after propagation [[#60](https://github.com/opencloud-eu/reva/pull/60)]
- Fix restoring files from the trashbin [[#63](https://github.com/opencloud-eu/reva/pull/63)]
- posix: invalidate old cache on move [[#61](https://github.com/opencloud-eu/reva/pull/61)]
- Use the correct folder for trash on decomposed fs [[#57](https://github.com/opencloud-eu/reva/pull/57)]
- posix: invalidate cache for deleted spaces [[#56](https://github.com/opencloud-eu/reva/pull/56)]
- use node to get space root path [[#53](https://github.com/opencloud-eu/reva/pull/53)]
- Fix failing trash tests [[#49](https://github.com/opencloud-eu/reva/pull/49)]
- remove unused metadata List() [[#48](https://github.com/opencloud-eu/reva/pull/48)]
- Fix handling deletions [[#47](https://github.com/opencloud-eu/reva/pull/47)]
- Fix integration tests after recent refactoring [[#42](https://github.com/opencloud-eu/reva/pull/42)]
- Fix revisions [[#40](https://github.com/opencloud-eu/reva/pull/40)]
- drop dash in decomposeds3 driver name [[#39](https://github.com/opencloud-eu/reva/pull/39)]
- Register decomposed_s3 with the proper name [[#38](https://github.com/opencloud-eu/reva/pull/38)]
- Assimilate mtime [[#27](https://github.com/opencloud-eu/reva/pull/27)]
- Remove some unused command completions [[#20](https://github.com/opencloud-eu/reva/pull/20)]
- renames: incorporating review feedback [[#16](https://github.com/opencloud-eu/reva/pull/16)]
- Fix branch name in expected failure files [[#12](https://github.com/opencloud-eu/reva/pull/12)]
- Fix references in expected failures files [[#10](https://github.com/opencloud-eu/reva/pull/10)]
- Align depend-a-bot config with main repo [[#8](https://github.com/opencloud-eu/reva/pull/8)]
- Cleanup xattr names [[#4](https://github.com/opencloud-eu/reva/pull/4)]
- Fix LDAP related tests [[#6](https://github.com/opencloud-eu/reva/pull/6)]
- Fix remaining unit test failure [[#5](https://github.com/opencloud-eu/reva/pull/5)]
- Fix build and cleanup [[#3](https://github.com/opencloud-eu/reva/pull/3)]

### 📈 Enhancement

- Benchmark fs [[#62](https://github.com/opencloud-eu/reva/pull/62)]
- Add support for the hybrid backend to the test helpers [[#50](https://github.com/opencloud-eu/reva/pull/50)]
- Add a hybrid metadatabackend [[#41](https://github.com/opencloud-eu/reva/pull/41)]
- Message pack metadata v2 [[#32](https://github.com/opencloud-eu/reva/pull/32)]
- Add option to disable the posix fs watcher [[#25](https://github.com/opencloud-eu/reva/pull/25)]
- Implement revisions for the posix fs [[#11](https://github.com/opencloud-eu/reva/pull/11)]
- Use a different kafka group id [[#15](https://github.com/opencloud-eu/reva/pull/15)]
- Add 'decomposed' and 'decomposed_s3' storage drivers [[#2](https://github.com/opencloud-eu/reva/pull/2)]

### 📦️ Dependency

- Bump go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc from 0.59.0 to 0.60.0 [[#99](https://github.com/opencloud-eu/reva/pull/99)]
- Bump github.com/onsi/ginkgo/v2 from 2.22.2 to 2.23.0 [[#100](https://github.com/opencloud-eu/reva/pull/100)]
- Bump go.opentelemetry.io/otel/sdk from 1.34.0 to 1.35.0 [[#98](https://github.com/opencloud-eu/reva/pull/98)]
- Bump github.com/go-chi/chi/v5 from 5.2.0 to 5.2.1 [[#97](https://github.com/opencloud-eu/reva/pull/97)]
- Bump github.com/prometheus/alertmanager from 0.27.0 to 0.28.1 [[#91](https://github.com/opencloud-eu/reva/pull/91)]
- Bump go.opentelemetry.io/otel/trace from 1.34.0 to 1.35.0 [[#92](https://github.com/opencloud-eu/reva/pull/92)]
- Bump go.etcd.io/etcd/client/v3 from 3.5.18 to 3.5.19 [[#87](https://github.com/opencloud-eu/reva/pull/87)]
- Bump github.com/go-playground/validator/v10 from 10.23.0 to 10.25.0 [[#86](https://github.com/opencloud-eu/reva/pull/86)]
- Bump github.com/tus/tusd/v2 from 2.6.0 to 2.7.1 [[#79](https://github.com/opencloud-eu/reva/pull/79)]
- Bump google.golang.org/grpc from 1.70.0 to 1.71.0 [[#80](https://github.com/opencloud-eu/reva/pull/80)]
- Bump github.com/prometheus/client_golang from 1.21.0 to 1.21.1 [[#72](https://github.com/opencloud-eu/reva/pull/72)]
- Bump golang.org/x/oauth2 from 0.27.0 to 0.28.0 [[#71](https://github.com/opencloud-eu/reva/pull/71)]
- Bump github.com/google/go-cmp from 0.6.0 to 0.7.0 [[#70](https://github.com/opencloud-eu/reva/pull/70)]
- Bump golang.org/x/text from 0.22.0 to 0.23.0 [[#69](https://github.com/opencloud-eu/reva/pull/69)]
- Bump golang.org/x/oauth2 from 0.26.0 to 0.27.0 [[#65](https://github.com/opencloud-eu/reva/pull/65)]
- Bump google.golang.org/protobuf from 1.36.3 to 1.36.5 [[#64](https://github.com/opencloud-eu/reva/pull/64)]
- Bump github.com/opencloud-eu/opencloud from 0.0.0-20250128123102-82fa07c003f4 to 1.0.0 [[#59](https://github.com/opencloud-eu/reva/pull/59)]
- Bump google.golang.org/grpc from 1.69.4 to 1.70.0 [[#58](https://github.com/opencloud-eu/reva/pull/58)]
- Bump github.com/go-sql-driver/mysql from 1.8.1 to 1.9.0 [[#55](https://github.com/opencloud-eu/reva/pull/55)]
- Bump github.com/nats-io/nats-server/v2 from 2.10.24 to 2.10.26 [[#54](https://github.com/opencloud-eu/reva/pull/54)]
- Bump github.com/rogpeppe/go-internal from 1.13.1 to 1.14.1 [[#51](https://github.com/opencloud-eu/reva/pull/51)]
- Bump github.com/minio/minio-go/v7 from 7.0.78 to 7.0.87 [[#52](https://github.com/opencloud-eu/reva/pull/52)]
- Bump github.com/go-jose/go-jose/v4 from 4.0.2 to 4.0.5 in the go_modules group [[#45](https://github.com/opencloud-eu/reva/pull/45)]
- Bump github.com/cheggaaa/pb from 1.0.29 to 2.0.7+incompatible [[#46](https://github.com/opencloud-eu/reva/pull/46)]
- Bump github.com/prometheus/client_golang from 1.20.5 to 1.21.0 [[#44](https://github.com/opencloud-eu/reva/pull/44)]
- Bump github.com/nats-io/nats.go from 1.38.0 to 1.39.1 [[#43](https://github.com/opencloud-eu/reva/pull/43)]
- Bump github.com/ceph/go-ceph from 0.30.0 to 0.32.0 [[#37](https://github.com/opencloud-eu/reva/pull/37)]
- Bump go.etcd.io/etcd/client/v3 from 3.5.16 to 3.5.18 [[#36](https://github.com/opencloud-eu/reva/pull/36)]
- Bump github.com/go-ldap/ldap/v3 from 3.4.8 to 3.4.10 [[#34](https://github.com/opencloud-eu/reva/pull/34)]
- Bump github.com/aws/aws-sdk-go from 1.55.5 to 1.55.6 [[#33](https://github.com/opencloud-eu/reva/pull/33)]
- Bump github.com/beevik/etree from 1.4.1 to 1.5.0 [[#30](https://github.com/opencloud-eu/reva/pull/30)]
- Bump golang.org/x/crypto from 0.32.0 to 0.33.0 [[#29](https://github.com/opencloud-eu/reva/pull/29)]
- Bump github.com/hashicorp/go-plugin from 1.6.2 to 1.6.3 [[#24](https://github.com/opencloud-eu/reva/pull/24)]
- Bump golang.org/x/oauth2 from 0.25.0 to 0.26.0 [[#23](https://github.com/opencloud-eu/reva/pull/23)]
- Bump inotifywaitgo to 0.0.9 [[#22](https://github.com/opencloud-eu/reva/pull/22)]
- Bump go-git to 5.13.0 (CVE-2025-21613) [[#19](https://github.com/opencloud-eu/reva/pull/19)]

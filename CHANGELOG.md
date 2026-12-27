# Changelog

## [0.10.1](https://github.com/sqlwarden/sqlwarden/compare/v0.10.0...v0.10.1) (2026-12-27)


### Features

* **access:** enforce scoped delegation grants (SQLW-320) ([c548254](https://github.com/sqlwarden/sqlwarden/commit/c5482541c711f34f943c69c8dd73c15ed6da9e30))
* **connection:** cap concurrent agent sessions per connection (SQLW-337) ([ac86bd4](https://github.com/sqlwarden/sqlwarden/commit/ac86bd458e120ed809587400202e2b49672671d6))
* **connection:** refuse agent actions at once at a session limit (SQLW-337) ([792af61](https://github.com/sqlwarden/sqlwarden/commit/792af61afb57b2c41ed1188783925227ec34b775))
* **engine:** enable agent actions on TiDB and SQL Server (SQLW-341) ([b3b4f85](https://github.com/sqlwarden/sqlwarden/commit/b3b4f855b45abb85dc249bcd42cc66010d4e756d))
* **engine:** enable read-only agent actions on CockroachDB (SQLW-341) ([9c7e1fd](https://github.com/sqlwarden/sqlwarden/commit/9c7e1fd05cae2f4281493dafeb600347c1942c5e))
* **engine:** enforce read-only agent actions on MariaDB, YugabyteDB and SQLite (SQLW-341) ([bb4a639](https://github.com/sqlwarden/sqlwarden/commit/bb4a639a2dcd6cff2e8839048345a008a532d75f))
* **engine:** enforce read-only transactions for delegated actions (SQLW-336) ([2dd1d33](https://github.com/sqlwarden/sqlwarden/commit/2dd1d330f94550d4cc0852d52575c0a248aea653))
* **execution:** enforce read-only mode for the database session (SQLW-336) ([1d30f0b](https://github.com/sqlwarden/sqlwarden/commit/1d30f0bc7a437627ac4d08c68b47cb1b31f158a3))
* **identity:** authenticate scoped credentials separately (SQLW-319) ([735c29f](https://github.com/sqlwarden/sqlwarden/commit/735c29f4e66a07a5d7cc9dcd21fde57ccd75d4aa))
* **oracle:** stop statements on the server and enable read-only agent actions (SQLW-341) ([7e0f3aa](https://github.com/sqlwarden/sqlwarden/commit/7e0f3aa788e5c48c05658255fd677c79b0214f24))
* **query:** audit agent actions and attribute denials to grants (SQLW-338) ([8d726a8](https://github.com/sqlwarden/sqlwarden/commit/8d726a823978743cba7adfe9fc41d7115901aa18))
* **query:** bound agent action time, results and rate (SQLW-342) ([28842da](https://github.com/sqlwarden/sqlwarden/commit/28842da13312a3a4786463551cf17eb8638e28ee))
* **query:** isolate and bound delegated database reads (SQLW-321) ([0d9487a](https://github.com/sqlwarden/sqlwarden/commit/0d9487ac062a65a04c362655bea4c629f9518cd4))
* **query:** let agents look up missing schema (SQLW-345) ([0c3bc98](https://github.com/sqlwarden/sqlwarden/commit/0c3bc983399e58cfa57bc630c165281ff1e91302))
* **query:** let agents read schema sources and relationships (SQLW-354) ([3b3a7da](https://github.com/sqlwarden/sqlwarden/commit/3b3a7daa9980320b87e341adc1d4dc2a734124af))


### Bug Fixes

* **catalog:** count private work when changing a connection target (SQLW-323) ([28a2c27](https://github.com/sqlwarden/sqlwarden/commit/28a2c27ba01c89213807ecfa0df4df7dc0517f20))
* **connection:** bound private database session cleanup (SQLW-324) ([74dfc11](https://github.com/sqlwarden/sqlwarden/commit/74dfc11ac33e7937d93a362a0e818493a03b43da))
* **connection:** isolate closing limits by session kind (SQLW-330) ([98f3686](https://github.com/sqlwarden/sqlwarden/commit/98f36867f758177072c89d3501164c92ce4dd1ae))
* **connection:** track cleanup of late database sessions (SQLW-325) ([0fbf8bd](https://github.com/sqlwarden/sqlwarden/commit/0fbf8bde46bc3565f757b249e01fc29768c02167))
* **connection:** track explain setup through cancellation (SQLW-356) ([9e198ea](https://github.com/sqlwarden/sqlwarden/commit/9e198ea084fbb2d3beb037a219fb6147c9c9bd36))
* **engine:** omit missing and hidden relations from inspection (SQLW-353) ([b249491](https://github.com/sqlwarden/sqlwarden/commit/b249491afc3c8683ae044fb6c04269fc414f6dcb))
* **engine:** return non-finite floats as text (SQLW-351) ([4c3f5e3](https://github.com/sqlwarden/sqlwarden/commit/4c3f5e3e9704829af291768fdccef922cbf82745))
* **execution:** preserve agent action stop outcomes across shutdown (SQLW-331) ([056080c](https://github.com/sqlwarden/sqlwarden/commit/056080ca037e14c6cede54f8a4a2a9a0f5b14904))
* **execution:** warn before cancelling with uncommitted Oracle changes (SQLW-341) ([bc32e2b](https://github.com/sqlwarden/sqlwarden/commit/bc32e2b3a085e91414d286bf2b83d2e4092cea1a))
* **ide:** say what a cancel on Oracle can really cost (SQLW-341) ([6f5b4e9](https://github.com/sqlwarden/sqlwarden/commit/6f5b4e9a7411b7859bd05b2e3343c548be4084f9))
* **mysql:** bound cancellation on frozen connections (SQLW-349) ([aef7bc3](https://github.com/sqlwarden/sqlwarden/commit/aef7bc3183b9e837bb9f6c7ab0e9c6e395fb73a4))
* **query:** count refused agent actions before authorization (SQLW-352) ([7a0f815](https://github.com/sqlwarden/sqlwarden/commit/7a0f815863cddef17d3d574529dcf4722ef23aa7))
* **query:** keep delegated reads running across token refresh (SQLW-329) ([161ad58](https://github.com/sqlwarden/sqlwarden/commit/161ad58b8e7e4b25adb46b1701db0610b3c9bf60))
* **query:** preserve delegated read stop outcomes after revocation (SQLW-327) ([5ac8ed9](https://github.com/sqlwarden/sqlwarden/commit/5ac8ed9c6bcad99966c893ef1635b33852619cdd))
* **settings:** validate only submitted organization overrides (SQLW-350) ([0970a32](https://github.com/sqlwarden/sqlwarden/commit/0970a32c39200093bb41de64ac6788e43dce0d0a))
* **sqlserver:** honor current limits for buffered queries (SQLW-326) ([ed411c0](https://github.com/sqlwarden/sqlwarden/commit/ed411c0575ed2be34556424932cdb8c5064bb683))

## [0.10.0](https://github.com/sqlwarden/sqlwarden/compare/v0.9.6...v0.10.0) (2026-12-24)


### ⚠ BREAKING CHANGES

* **api:** return the changed record from every update (SQLW-291)
* **connections:** refuse stale saves and separate the conflict codes (SQLW-283)
* **web:** make list keys and error codes consistent (SQLW-263)
* **web:** remove GET /me and environment URLs for one connection (SQLW-265)

### Features

* **api:** return the changed record from every update (SQLW-291) ([c5d5e3e](https://github.com/sqlwarden/sqlwarden/commit/c5d5e3eea163f6d62c82271a0364f1ef9b8b6a47))
* **execution:** answer a cancel at once and close the session in the background (SQLW-309) ([36fbee0](https://github.com/sqlwarden/sqlwarden/commit/36fbee08d3484924590043b77ebdf48e866a6290))
* **execution:** report what a cancel ends besides the statement (SQLW-305) ([5090f98](https://github.com/sqlwarden/sqlwarden/commit/5090f9880c5569c6e92b2b3b732cdc04a9f13859))
* **frontend:** explain and block owner-level permissions in custom roles (SQLW-314) ([765713f](https://github.com/sqlwarden/sqlwarden/commit/765713f633415c45388018837811bab08b8d607f))
* **ide:** ask about an open transaction before a tab switches its connection (SQLW-300) ([80d1a6c](https://github.com/sqlwarden/sqlwarden/commit/80d1a6c4a119e2947f64c9efd91490acb1afd29c))
* **ide:** ask before a cancel that rolls back changes and say what it ended (SQLW-305) ([c0d1cb3](https://github.com/sqlwarden/sqlwarden/commit/c0d1cb3dc231a3056c57a6900247f2a449599544))
* **ide:** stop half-read results and guard open transactions (SQLW-300) ([2c91a54](https://github.com/sqlwarden/sqlwarden/commit/2c91a54b1203e1b0e81b218013b9efc73451d841))
* **rbac:** keep owner-level permissions to the built-in Owner role (SQLW-314) ([4b13f17](https://github.com/sqlwarden/sqlwarden/commit/4b13f1778df3001c39a77017212712c1078cdcc6))
* **sqlserver:** cancel only the running statement and keep the session (SQLW-301) ([7aa93c1](https://github.com/sqlwarden/sqlwarden/commit/7aa93c1201375eb714be7dad5509f8f4dcc6004e))
* **ui:** remove a member and delete a team (SQLW-307) ([b8ae240](https://github.com/sqlwarden/sqlwarden/commit/b8ae240388763c282380023bd1ce8151397be606))
* **ui:** say when database sessions are still open after a removal (SQLW-298) ([4dce37a](https://github.com/sqlwarden/sqlwarden/commit/4dce37a9dcb21e3d7e5cbfeda00bd2de29a120cf))


### Bug Fixes

* **access:** use the glossary words in built-in role descriptions (SQLW-292) ([222e1ed](https://github.com/sqlwarden/sqlwarden/commit/222e1edf9058f62fb59ca7d5cca57ec3e1cbde62))
* **connections:** refuse stale saves and separate the conflict codes (SQLW-283) ([652cd6f](https://github.com/sqlwarden/sqlwarden/commit/652cd6fe56c8bef43d02a3518b738a2e253ff334))
* **connection:** switch explain settings off after a cancelled explain (SQLW-301) ([ed0c51c](https://github.com/sqlwarden/sqlwarden/commit/ed0c51cf0df3a67207d2fb9bd884ec72a5ed0ca8))
* **database:** enforce SQLite foreign keys on every connection (SQLW-288) ([b383316](https://github.com/sqlwarden/sqlwarden/commit/b3833168d4dfe17d8e165dc62694a1ec71d55b76))
* **deps:** bump github.com/klauspost/compress ([a60b305](https://github.com/sqlwarden/sqlwarden/commit/a60b305118845de7736c6917e1625cecb388e449))
* **deps:** bump github.com/klauspost/compress from 1.18.7 to 1.20.2 in the go-security group across 1 directory ([#83](https://github.com/sqlwarden/sqlwarden/issues/83)) ([a60b305](https://github.com/sqlwarden/sqlwarden/commit/a60b305118845de7736c6917e1625cecb388e449))
* end an SSH handshake with the connect timeout (SQLW-303) ([1431a95](https://github.com/sqlwarden/sqlwarden/commit/1431a9561d7c00f685f672e064b9d40ae10f4f32))
* **engine:** keep the guessing SQL classifier out of release builds (SQLW-289) ([cdf3846](https://github.com/sqlwarden/sqlwarden/commit/cdf3846b3e63720169c116a579d484f214b7ad78))
* **engine:** return the rows of locking reads (SQLW-312) ([b40aeb5](https://github.com/sqlwarden/sqlwarden/commit/b40aeb5ae9e016b6947c27bd624dc4866c14b1d3))
* **execution:** stop cancelled cursor queries on the database (SQLW-294) ([ab0b3a8](https://github.com/sqlwarden/sqlwarden/commit/ab0b3a804466af642f82685cc65bf4515c1cc93f))
* **execution:** stop the query when a half-read result is closed (SQLW-300) ([f3e047a](https://github.com/sqlwarden/sqlwarden/commit/f3e047aff28d63076b461d97433457b7e8f2e1ba))
* **frontend:** show disabled checkboxes as disabled (SQLW-314) ([e8de3f7](https://github.com/sqlwarden/sqlwarden/commit/e8de3f7df0030b37927e178a19e8433e0d73056e))
* **ide:** confirm and cancel runs from every entry point (SQLW-287) ([7bdb78c](https://github.com/sqlwarden/sqlwarden/commit/7bdb78c882df8f07245068e97e34fcef014fff21))
* **ide:** keep the schema tree open when a database session expires (SQLW-302) ([550c227](https://github.com/sqlwarden/sqlwarden/commit/550c227855d0eea8dec2234a202ecfa9c0f37a72))
* **ide:** load expanded tree folders when a database session opens (SQLW-299) ([43fdda1](https://github.com/sqlwarden/sqlwarden/commit/43fdda1b14a368ac204caae479bc99be30889408))
* **ide:** refresh the transaction state after a failed page of a result (SQLW-301) ([2b8af36](https://github.com/sqlwarden/sqlwarden/commit/2b8af36a5e30c67d4d9c1624d74936e90757e068))
* keep a slow database from blocking other users' sessions (SQLW-303) ([5b321ab](https://github.com/sqlwarden/sqlwarden/commit/5b321ab4e7a4eb45ba33d10abc756328f70bfcd2))
* **mysql:** do not count TABLE INTO and executable comments as reads (SQLW-304) ([558cc75](https://github.com/sqlwarden/sqlwarden/commit/558cc75f48c147d8ad2a42cf18adef746d5afa38))
* **mysql:** require conn:execute for every executable comment (SQLW-315) ([0556f86](https://github.com/sqlwarden/sqlwarden/commit/0556f86a3294972c160b39a0dbf383dc4539b368))
* **oracle:** read spacing like the server so FOR UPDATE is never a read (SQLW-308) ([5aeaec8](https://github.com/sqlwarden/sqlwarden/commit/5aeaec86eb5f138bbf650ae177903cff98a76da8))
* **orgs:** refuse removals that take owner-level permissions the caller lacks (SQLW-310) ([4af00bb](https://github.com/sqlwarden/sqlwarden/commit/4af00bb214562446c892fc33c41527aad76c398b))
* **orgs:** refuse role changes that take owner-level permissions the caller lacks (SQLW-310) ([1205ece](https://github.com/sqlwarden/sqlwarden/commit/1205ece1afcea0333fdb183fd485f232a5137847))
* **postgres:** require conn:execute for COPY with programs or server files (SQLW-316) ([c5e38fa](https://github.com/sqlwarden/sqlwarden/commit/c5e38fa1714b6fefd5488751d21b05ee0102ac2e))
* **query:** ask before a missing WHERE in scripts of unknown class (SQLW-295) ([c5a0354](https://github.com/sqlwarden/sqlwarden/commit/c5a03540e49b789443c569ad60fe6c8b98b6c257))
* **rbac:** check the caller again while granting or revoking owner-level roles (SQLW-313) ([2408d4d](https://github.com/sqlwarden/sqlwarden/commit/2408d4ddea7b61273a1860b61072b132ff9df0eb))
* **rbac:** refuse duplicate role names without changing the existing role (SQLW-317) ([f7475e2](https://github.com/sqlwarden/sqlwarden/commit/f7475e2783e40b981a0cac033ec08ebb919a5f10))
* **sqlserver:** require conn:ddl for SELECT INTO and read spacing like the server (SQLW-304) ([ef22b61](https://github.com/sqlwarden/sqlwarden/commit/ef22b615283500bbe30ec5eda016baaa81c92742))
* **sqlserver:** require conn:execute for INSERT ... EXEC (SQLW-311) ([6928806](https://github.com/sqlwarden/sqlwarden/commit/69288064ef7c055ffe189edeaefec828d64fcb7f))
* **sqlserver:** require conn:execute for locking hints and OPENQUERY and keep showing their rows (SQLW-308) ([9fc71b1](https://github.com/sqlwarden/sqlwarden/commit/9fc71b1f3ee2bd4fc4957b094bf1007ba7e32e48))
* **ui:** apply the glossary to UI text, errors and docs (SQLW-262) ([73a0462](https://github.com/sqlwarden/sqlwarden/commit/73a04622ba72edeb65f78c457778adeaecce1e35))
* **ui:** open the confirmation from the keyboard in access lists (SQLW-306) ([088f7ca](https://github.com/sqlwarden/sqlwarden/commit/088f7ca72d6ea71de650e7b4bc69ef35fccbc28e))
* **ui:** show team members on the page of an organization role assignment (SQLW-306) ([1c72c1f](https://github.com/sqlwarden/sqlwarden/commit/1c72c1f338d13e4e3e05e0459b920d0e5d9e6fc2))
* **ui:** show the page of a workspace role assignment (SQLW-306) ([56ec880](https://github.com/sqlwarden/sqlwarden/commit/56ec8801f8470dcf7330c87368668bcd69a39003))


### Performance Improvements

* **access:** load authorization facts once per operation (SQLW-285) ([23b67c4](https://github.com/sqlwarden/sqlwarden/commit/23b67c4f89c270619e394654b42add075db52fb7))
* **access:** prefetch policy facts for restricted lists in one batch (SQLW-286) ([d612bb9](https://github.com/sqlwarden/sqlwarden/commit/d612bb961561cd44c200d299521fca4b8147a88a))
* **files:** read content metadata of listed files in one query (SQLW-279) ([1c948f1](https://github.com/sqlwarden/sqlwarden/commit/1c948f1c19fbaea47d2a8fff7493792eea9e23ba))


### Documentation

* add product glossary and correct outdated wording (SQLW-257) ([17f1fed](https://github.com/sqlwarden/sqlwarden/commit/17f1fedf91db34b49508d56abb84e4376f5e5b62))
* add regression test inventory and removal batches (SQLW-259) ([c68f60f](https://github.com/sqlwarden/sqlwarden/commit/c68f60f069f9b18bf865834a5f0a336cc57b560f))
* add the session isolation rules for contributors (SQLW-303) ([c71e528](https://github.com/sqlwarden/sqlwarden/commit/c71e52899d795e15c38130f510c45fbd1d44bfe3))
* call it the application database and drop the dependency list and its test (SQLW-290) ([98f8c6a](https://github.com/sqlwarden/sqlwarden/commit/98f8c6a1f23e6bf9006bb7896eafa8fe43388143))
* describe locking reads and hidden queries that are no longer reads (SQLW-308) ([d4af95a](https://github.com/sqlwarden/sqlwarden/commit/d4af95acfca4e49e32368ea0f0a147d6201b6c73))
* describe locking reads that show their rows (SQLW-312) ([6b80334](https://github.com/sqlwarden/sqlwarden/commit/6b80334b8cd89149bc63c70f2caf09a51ae3cbb4))
* describe owner-level permissions in custom roles (SQLW-314) ([733d926](https://github.com/sqlwarden/sqlwarden/commit/733d92697be532f8be3fa4d98f174cc1b20cd3eb))
* describe sessions that close in the background after a cancel (SQLW-309) ([5d7c4fa](https://github.com/sqlwarden/sqlwarden/commit/5d7c4fae709efe3dee370454c895421465eb6719))
* describe the frontend test command and the supported Node.js versions (SQLW-297) ([8ffd242](https://github.com/sqlwarden/sqlwarden/commit/8ffd2425d0e49148ca78e8c8355be7132cf41297))
* describe the owner-level check inside the write transaction (SQLW-313) ([fadd04d](https://github.com/sqlwarden/sqlwarden/commit/fadd04d6bd96519675c58844940bada61ef168d7))
* describe the permission for INSERT ... EXEC on SQL Server (SQLW-311) ([0fc4657](https://github.com/sqlwarden/sqlwarden/commit/0fc46575cfb6b61ea7e373b3d533801adf5b4133))
* describe the question before a cancel and what a cancel reports (SQLW-305) ([91b3deb](https://github.com/sqlwarden/sqlwarden/commit/91b3deb409c30b1c6bf15a09599e0b12ebe98912))
* describe the statements that are no longer reads (SQLW-304) ([64b95d9](https://github.com/sqlwarden/sqlwarden/commit/64b95d904a8f0e8225aa1a4a51686f6ea3182849))
* describe who can take owner-level permissions (SQLW-310) ([f830d23](https://github.com/sqlwarden/sqlwarden/commit/f830d2330a7e574d1e874c735ea4951fa4ab4a37))
* document exported identifiers of the domain packages (SQLW-261) ([44ebae4](https://github.com/sqlwarden/sqlwarden/commit/44ebae41f13c8ab3469f56c8d4c5f3201ee57343))
* document exported identifiers of the engine, schema and transport packages (SQLW-261) ([5b7831f](https://github.com/sqlwarden/sqlwarden/commit/5b7831f22206249f53c2a76ce509c1406398e16c))
* **frontend:** use the glossary words in comments (SQLW-290) ([2cc2987](https://github.com/sqlwarden/sqlwarden/commit/2cc298797cbb8028a20cdfccbeca9ae3832ce2bc))
* inventory API routes and record support decisions (SQLW-258) ([1d65a6a](https://github.com/sqlwarden/sqlwarden/commit/1d65a6a45aa126bcc85ab9e226c02caa1d8ce0e5))
* list what is new since v0.9.6 in the upgrade guide ([7ecd53a](https://github.com/sqlwarden/sqlwarden/commit/7ecd53aafa97baeda0745524704cc6f7a8c05381))
* record results of the obsolete path removal (SQLW-265) ([e190ecb](https://github.com/sqlwarden/sqlwarden/commit/e190ecbcb172a5df102d7c4a819c64017d9e56c9))
* record the approved package hierarchy (SQLW-260) ([05ed504](https://github.com/sqlwarden/sqlwarden/commit/05ed5049f4bdcb2ca2385aa9f91642d680d047ce))
* require a real-world example in tickets ([0b93ddf](https://github.com/sqlwarden/sqlwarden/commit/0b93ddfbf4923246dd799e9fb1d154121570dd84))
* use one glossary for product and code and list every Go package (SQLW-290) ([68578bd](https://github.com/sqlwarden/sqlwarden/commit/68578bdebe0bde898686888c018559eade75b707))
* use the glossary words in Go comments (SQLW-290) ([ffd61d3](https://github.com/sqlwarden/sqlwarden/commit/ffd61d3b8f2e3319ba67d3169b3359b9efacd20b))


### Code Refactoring

* **catalog:** read secret states once per connection update plan (SQLW-279) ([d1215f7](https://github.com/sqlwarden/sqlwarden/commit/d1215f79faec57d7180671789e36791d43db78c7))
* **catalog:** share one connect failure category between catalog and web (SQLW-280) ([65a393d](https://github.com/sqlwarden/sqlwarden/commit/65a393d4ccde98f5b655bf84be827810da79b530))
* **completion:** clarify SQL completion package ownership (SQLW-249) ([55c6969](https://github.com/sqlwarden/sqlwarden/commit/55c6969bdbcbe1c5c1c858ef0b508391a676a785))
* **edition:** move internal/community to internal/edition/community (SQLW-271) ([159de0f](https://github.com/sqlwarden/sqlwarden/commit/159de0fe4ed4be58ff0b8142562251bb2b14d5ee))
* **encrypt:** move internal/encrypt to internal/platform/encrypt (SQLW-271) ([2db2046](https://github.com/sqlwarden/sqlwarden/commit/2db2046b1a121ea635e886ee0597826307107c13))
* **engine:** move pkg/result to internal/engine/result (SQLW-269) ([b4a566b](https://github.com/sqlwarden/sqlwarden/commit/b4a566bd30313d69f94545e15039ee13f85483bc))
* **engine:** split long inspection, DDL and completion functions (SQLW-276) ([f25d927](https://github.com/sqlwarden/sqlwarden/commit/f25d927b6559e6ca6003210007f10482479fe627))
* **execution:** move internal/exports to execution/resultstream (SQLW-272) ([8a7b637](https://github.com/sqlwarden/sqlwarden/commit/8a7b637c59ae47de5f3794dcfdaaa468e11af911))
* **execution:** replace the stateless resultstream service with a function (SQLW-281) ([6b6043a](https://github.com/sqlwarden/sqlwarden/commit/6b6043a87e00ce4ccb351ac50e27c59af96abede))
* **exports:** rename internal/exportjob to internal/exports (SQLW-272) ([5a02254](https://github.com/sqlwarden/sqlwarden/commit/5a0225435961a1f449fb341614b681f481273d57))
* **files:** move internal/filestore to internal/files/filestore (SQLW-272) ([236ab4d](https://github.com/sqlwarden/sqlwarden/commit/236ab4da379a5c3d1d166c7442b7a5df1429f606))
* **frontend:** read API errors only from the standard envelope (SQLW-265) ([e3c81cb](https://github.com/sqlwarden/sqlwarden/commit/e3c81cbeac51a6c96854fb0b8bd78f7fe29842e4))
* **frontend:** share one sign-out workflow across the user menus (SQLW-281) ([591f608](https://github.com/sqlwarden/sqlwarden/commit/591f608b9b8565f075e9e7f65c4181b0eb5806d4))
* handle ignored errors and remove unused Go code (SQLW-284) ([116bb47](https://github.com/sqlwarden/sqlwarden/commit/116bb476c594a1f9aac5d2efc144399fe6e438b2))
* **services:** narrow composition dependencies and drop forwarding adapters (SQLW-278) ([aafa9de](https://github.com/sqlwarden/sqlwarden/commit/aafa9de1a99e85dc76e77304d4bd8227dba8296b))
* **services:** split long service and store functions (SQLW-276) ([cc35dcd](https://github.com/sqlwarden/sqlwarden/commit/cc35dcd4e8f9d513ea827bfe68deef1fe57a6832))
* **settings:** keep the target denial message next to its errors (SQLW-280) ([6001844](https://github.com/sqlwarden/sqlwarden/commit/60018444b62b901c9818b02bcbcdaa021b1597f0))
* **smtp:** move internal/smtp to internal/platform/smtp (SQLW-271) ([f1cf311](https://github.com/sqlwarden/sqlwarden/commit/f1cf311aab0867c493bdbdf9404ac1df4f846a0d))
* **smtp:** remove dead utility packages and trim template helpers (SQLW-268) ([a12fbf7](https://github.com/sqlwarden/sqlwarden/commit/a12fbf7f60958cbe53a9581bb73e1923e0a61da6))
* **version:** move internal/version to internal/platform/version (SQLW-271) ([bee1270](https://github.com/sqlwarden/sqlwarden/commit/bee12703078225320d2b757c907bc057a1e1d7d4))
* **web:** make list keys and error codes consistent (SQLW-263) ([1d084bd](https://github.com/sqlwarden/sqlwarden/commit/1d084bdb0b86f866ee68ea2d9ee28ea501c50d35))
* **web:** move request, response and clientip under internal/web (SQLW-270) ([524f5fd](https://github.com/sqlwarden/sqlwarden/commit/524f5fde9792bb639d7bedabcf0c4395764aa736))
* **web:** register routes per resource (SQLW-276) ([524a3df](https://github.com/sqlwarden/sqlwarden/commit/524a3df7af4f6e14db26309ac946b3c0b3b3e831))
* **web:** remove GET /me and environment URLs for one connection (SQLW-265) ([9c8be0b](https://github.com/sqlwarden/sqlwarden/commit/9c8be0b90dffc95f9a23e4d914f87714d5739fe9))

## [0.9.6](https://github.com/sqlwarden/sqlwarden/compare/v0.9.5...v0.9.6) (2026-12-22)


### Features

* **app:** establish composition and configuration foundation (SQLW-208) ([027e3c1](https://github.com/sqlwarden/sqlwarden/commit/027e3c176be4561c8e27c264e64ab1faa730cb38))
* **authz:** enforce outsider 404, credential ceiling, and deny audit in the requirer (SQLW-219) ([03a09e9](https://github.com/sqlwarden/sqlwarden/commit/03a09e95aa9134d1bb9d09c64549b5d8e7a81faa))
* **authz:** move organization and catalog authorization into services (SQLW-214) ([d8d1c82](https://github.com/sqlwarden/sqlwarden/commit/d8d1c82eb1fdc1002df2781698da5ee1c4217641))
* **authz:** move query and workspace authorization into services (SQLW-213) ([ad3ac2f](https://github.com/sqlwarden/sqlwarden/commit/ad3ac2f9d168e3788d650596467a06b0ddddcb37))
* **connections:** auto-convert legacy connections, flag needs re-entry, and remove personal spaces (SQLW-229, SQLW-231, SQLW-232) ([81d4e85](https://github.com/sqlwarden/sqlwarden/commit/81d4e85ce72b5edcbbd9e23ac9fc475549a68d9e))
* **credentials:** add structured secrets and audited reveal (SQLW-212) ([addd565](https://github.com/sqlwarden/sqlwarden/commit/addd565f01b5545632432c79f20e2e962c849db6))
* **edition:** add edition composition and expiring role bindings (SQLW-210) ([371d8a1](https://github.com/sqlwarden/sqlwarden/commit/371d8a11a13f0314b44a16574abefcc1e68f4424))
* **execution:** add runtime-owned target sessions (SQLW-211) ([680523a](https://github.com/sqlwarden/sqlwarden/commit/680523a944b4cfd395a9d75410a4a0efd613040c))
* **execution:** cancel running statements without dropping the session (SQLW-223) ([70d2a7c](https://github.com/sqlwarden/sqlwarden/commit/70d2a7cbd274cd88904db589534475304690b3ad))
* **identity:** add deployment profiles and principal authentication (SQLW-209) ([471b464](https://github.com/sqlwarden/sqlwarden/commit/471b4645b6dc23380c34af6b76a447b2f21b6f7f))
* **scaling:** add process kinds, cache invalidation, services bundle, and Helm chart (SQLW-215) ([4dcbeca](https://github.com/sqlwarden/sqlwarden/commit/4dcbeca6c0b31eb06642442091d96b0c32d4b148))
* **sessions:** revoke live sessions on every access removal and report pending revocation (SQLW-220) ([2a721c3](https://github.com/sqlwarden/sqlwarden/commit/2a721c3d0eabfd7468cc10e22e38702f2a9e17ba))


### Bug Fixes

* **access:** list connections only for read or runtime permissions (SQLW-247) ([e95186b](https://github.com/sqlwarden/sqlwarden/commit/e95186be1ebdee5ff317f14b07afb865ad246fa6))
* **auth:** keep the wrong-account flow for accepted invitations (SQLW-247) ([b54e129](https://github.com/sqlwarden/sqlwarden/commit/b54e129ab4e0750e5f63f824772c6d71d6ae67a6))
* **authz:** revoke sessions on access reduction, enforce org sessions, guard owners transactionally, and close audit gaps (SQLW-233, SQLW-234, SQLW-235, SQLW-236, SQLW-237, SQLW-238) ([7fdf4e0](https://github.com/sqlwarden/sqlwarden/commit/7fdf4e0fc9a2dc493c50a839d76e8f4624d7ac3e))
* **build:** restore assets static placeholder and correct upgrade notes (SQLW-245) ([3e7c518](https://github.com/sqlwarden/sqlwarden/commit/3e7c518a289a61de1f7662b4a0312f0d5eba107d))
* **catalog:** bound list discovery by binding expiry, ceiling and policy decorators (SQLW-247) ([dd8aa45](https://github.com/sqlwarden/sqlwarden/commit/dd8aa4547eb9674e41d259c8d31cf092accd83f5))
* **catalog:** write connection create and update in one transaction under the row lock (SQLW-247) ([9eedeee](https://github.com/sqlwarden/sqlwarden/commit/9eedeee90a0b0030d8d4fa3303ea4400b0e61f9d))
* **credentials:** keep legacy connections unconverted when the engine cannot rebuild their dsn (SQLW-247) ([6b362ff](https://github.com/sqlwarden/sqlwarden/commit/6b362ff9e86f5cfffa0098bdf18eda7592601e3f))
* **credentials:** widen legacy DSN parsing, add prefer TLS, and make key rotation compare-and-swap (SQLW-221) ([e5ef8b7](https://github.com/sqlwarden/sqlwarden/commit/e5ef8b78a9d7685cd3cbbab322c4fe7f1eb3b6ff))
* **database:** keep SQL and bound values out of slow-query logs (SQLW-247) ([ca643fc](https://github.com/sqlwarden/sqlwarden/commit/ca643fc3b632e5e30ac7d46851072c967167dc2f))
* **deploy:** cap serving replicas and apply desktop dsn default after load (SQLW-218) ([16dd72d](https://github.com/sqlwarden/sqlwarden/commit/16dd72dc33160c4a47dc906960ef227bbf96391a))
* **edition:** stop restrictive policy mutating the baseline permissions (SQLW-247) ([729307a](https://github.com/sqlwarden/sqlwarden/commit/729307a0a26683fcc3ce11c66ba50a68e203a3f8))
* **engines:** protect transactions on explain cancel, wire statement cancel, and move editor dialect into the engine registry (SQLW-242) ([3152119](https://github.com/sqlwarden/sqlwarden/commit/3152119b9f3d4f2f4e8c523a4e7ea3b5dcd89999))
* **execution:** run EXPLAIN teardown once on the pinned connection (SQLW-247) ([e19ee69](https://github.com/sqlwarden/sqlwarden/commit/e19ee6904285cf7eeee348304c62cafc41e49da3))
* **execution:** serialize export streams with the session (SQLW-247) ([72d9c20](https://github.com/sqlwarden/sqlwarden/commit/72d9c20e5eda95a4f3a49f76af810f1690f1f4d1))
* **exportjob:** cancel the stream when the file write fails (SQLW-247) ([46fcfb7](https://github.com/sqlwarden/sqlwarden/commit/46fcfb75a377338961e031dbdf01e8e43182b501))
* **frontend:** single edition gate decision, engine registry ids, and prefer TLS mode (SQLW-224) ([8fdadb9](https://github.com/sqlwarden/sqlwarden/commit/8fdadb9dea6d8d00071c8b54acf12fe79999f310))
* **ide:** adopt only the signed-in account's sessions (SQLW-247) ([ab9f3d1](https://github.com/sqlwarden/sqlwarden/commit/ab9f3d1dfdc373ab054e16575eae6c021237294e))
* **ide:** gate connection form submit on field spec readiness (SQLW-247) ([b28d5da](https://github.com/sqlwarden/sqlwarden/commit/b28d5da842baeacce6d1988afd0deee734dd03a2))
* **ide:** hide revealed secrets when TLS or SSH is disabled (SQLW-247) ([a67cece](https://github.com/sqlwarden/sqlwarden/commit/a67cecea4c770d336371c89c2195b77f54088ba2))
* **ide:** normalize resource ids in query keys (SQLW-247) ([882a834](https://github.com/sqlwarden/sqlwarden/commit/882a8348c0fb1b0b241e1e79179710733b068874))
* **identity:** generate refresh tokens from crypto/rand (SQLW-247) ([57a972e](https://github.com/sqlwarden/sqlwarden/commit/57a972e0e70e0bafc31aadaff35a93021bdf054c))
* **ide:** send one server cancel per toolbar cancel (SQLW-247) ([5df7551](https://github.com/sqlwarden/sqlwarden/commit/5df75512702299f83eca9805c25f3c5b5d56370c))
* **ide:** stop edit connection resending stale access mode (SQLW-247) ([2c1be96](https://github.com/sqlwarden/sqlwarden/commit/2c1be962c76d94a53dfa2c855e79fdb13fb99442))
* **lint:** resolve staticcheck findings ([6f1abab](https://github.com/sqlwarden/sqlwarden/commit/6f1ababe83456ed0117a301f019a3b4c0bd58da8))
* **orgs:** audit team membership changes and redirect already accepted invitations (SQLW-243) ([d16ed2f](https://github.com/sqlwarden/sqlwarden/commit/d16ed2f2bc442f091d01d362d9569a34179a7647))
* **orgs:** revoke sessions when demoting a member (SQLW-247) ([4bec5f4](https://github.com/sqlwarden/sqlwarden/commit/4bec5f4fb6d63d0b45ece3d2a251f436b643d17b))
* **orgs:** revoke team member sessions across team policy scopes (SQLW-247) ([089725d](https://github.com/sqlwarden/sqlwarden/commit/089725d3382e718aa63a55a62d4d4c68c65c8e38))
* **platform:** bounded shutdown, readiness ping, settings appliers outside web, and architecture guards (SQLW-225) ([5be28d4](https://github.com/sqlwarden/sqlwarden/commit/5be28d42d36cc41fe9da8c17fef9b35f1469e4ad))
* **query:** log engine error codes instead of driver error text (SQLW-247) ([76938b3](https://github.com/sqlwarden/sqlwarden/commit/76938b3e5cd69baec758150609654aaf7204a0ec))
* **query:** record statement-class refusals as access denials (SQLW-247) ([e73adc0](https://github.com/sqlwarden/sqlwarden/commit/e73adc0b804a063983fd6719aec1b38198c5a75b))
* **query:** refuse non-read statements on query cursors (SQLW-247) ([68be4a9](https://github.com/sqlwarden/sqlwarden/commit/68be4a96f77a363d67e7a9efd73f810aabcd6f44))
* **rbac:** check and bind policy grants in one locked transaction (SQLW-247) ([39435d7](https://github.com/sqlwarden/sqlwarden/commit/39435d714dca5840929da2eb5df7aeb1a18ddddc))
* **rbac:** report duplicate org role names as validation errors (SQLW-247) ([6137692](https://github.com/sqlwarden/sqlwarden/commit/6137692533ede867fbd50b218a2e48d746703929))
* **services:** cache instance admin lookup, trim metadata reads, and tighten audit and error paths (SQLW-240) ([08ef849](https://github.com/sqlwarden/sqlwarden/commit/08ef84982844d2f97bb52a565543bf3bb556ac9e))
* **settings:** apply settings updates under a row lock (SQLW-247) ([d32f031](https://github.com/sqlwarden/sqlwarden/commit/d32f0313c820e75422926587f228a2f9e52f38b6))
* **web:** abort failed exports, harden file content and proxy trust, honor org probe limits, and align list keys (SQLW-227) ([4254f08](https://github.com/sqlwarden/sqlwarden/commit/4254f0889d428a1d0c93ccb76ad58350f279ffa9))
* **web:** align handler order, shared error mapping, and transport contracts (SQLW-222) ([51ddfc5](https://github.com/sqlwarden/sqlwarden/commit/51ddfc5f6612146344537055ebac6600ac49db1f))


### Documentation

* consolidate dynamic completion architecture (SQLW-190, SQLW-191) ([e3049d8](https://github.com/sqlwarden/sqlwarden/commit/e3049d89f3ba5fb52f04ecf329277c1e40d61401))
* **rbac:** document the scope of the hold-to-grant rule (SQLW-243) ([4f4acf9](https://github.com/sqlwarden/sqlwarden/commit/4f4acf9bfef41d07be2502e28031a7ffb1321de9))
* **readme:** require Go 1.26.11 or newer ([455d5e9](https://github.com/sqlwarden/sqlwarden/commit/455d5e9b6ccd4b12c006e766d1af561246782bdc))


### Code Refactoring

* **access:** read authorization from the database on every check (SQLW-247) ([d8ca3ee](https://github.com/sqlwarden/sqlwarden/commit/d8ca3ee843d4f19c8fde09448a703f10a386ceaf))
* **catalog:** require the injected requirer (SQLW-247) ([7b30134](https://github.com/sqlwarden/sqlwarden/commit/7b301343f14dc6255a0f3904d8a58f06795afb44))
* **frontend:** route API calls through lib/api/queries and guard the client boundary (SQLW-230) ([ad323e1](https://github.com/sqlwarden/sqlwarden/commit/ad323e17a4c1e2d23254ea1c1f251b835ea64fee))
* **services:** consolidate shared helpers and ports (SQLW-239) ([75be1e1](https://github.com/sqlwarden/sqlwarden/commit/75be1e1bd477dfa5c157a8bc1a46b1057f5a9633))
* **services:** input structs, neutral pagination, validation unwrap, New(Deps), and mutation audits (SQLW-226) ([2d545c1](https://github.com/sqlwarden/sqlwarden/commit/2d545c17a5724a12bab86d32d84af830b7b45eff))

## [0.9.5](https://github.com/sqlwarden/sqlwarden/compare/v0.9.4...v0.9.5) (2026-12-07)


### Bug Fixes

* **deps:** update Go dependencies to resolve security advisories in chi, opentelemetry, klauspost/compress, moby/go-archive, moby/sys/user and edwards25519 ([75c40e8](https://github.com/sqlwarden/sqlwarden/commit/75c40e87aa9e4a75eaa0ebe4c4c4d264337b9034))
* update Go to 1.26.11 and resolve staticcheck finding ([de26882](https://github.com/sqlwarden/sqlwarden/commit/de268829ba21d13be2e4511fc81f8d59b4a4d831))

## [0.9.4](https://github.com/sqlwarden/sqlwarden/compare/v0.9.3...v0.9.4) (2026-10-02)


### Features

* **completion:** load completion metadata on demand and add SQL Server object completion (SQLW-191) ([8d1ce59](https://github.com/sqlwarden/sqlwarden/commit/8d1ce594bc1a62b9b1d1417c99cbd9bee8b2ddf3))
* **ide:** distinguish focused and unfocused tab surfaces (SQLW-184) ([46027a1](https://github.com/sqlwarden/sqlwarden/commit/46027a1d5eb5b589acf4ebd7ab2e8875c17e67d4))
* **ide:** editor-owned toolbar, shell/editor surface tokens, transaction control redesign (SQLW-177) ([0915188](https://github.com/sqlwarden/sqlwarden/commit/09151885d7f7b2ec8c96c5ec175c59d810949448))
* **ide:** implement a persistent bottom toolbar, move history and favorites to bottom toolbar (SQLW-175) ([4850224](https://github.com/sqlwarden/sqlwarden/commit/4850224b758bc2c19727920966a4d1ea62187ff5))
* **ide:** move results/history/favorites switcher to header of bottom panel as middle divider (SQLW-177) ([e9603a6](https://github.com/sqlwarden/sqlwarden/commit/e9603a6fe980d98b1ef7940d80b991e1418619ec))
* **ide:** redesign history/favorites as tables with drag-to-editor (SQLW-177) ([02519ed](https://github.com/sqlwarden/sqlwarden/commit/02519ed61b0fed65425e2977ad9baaaa7713fbce))
* **ide:** rerun queries from results and history with connect prompt (SQLW-183) ([36c2e4d](https://github.com/sqlwarden/sqlwarden/commit/36c2e4d2e09473f548f6b6629a13f943645f4a31))
* **ide:** restyle database navigator and panel surfaces and make raw csv editable (SQLW-196) ([56c5efb](https://github.com/sqlwarden/sqlwarden/commit/56c5efbf507569deb44eb1a2cdfdef904f4c73b6))
* **ide:** third user feedback round UI changes implementation (SQLW-180) ([3f1ad84](https://github.com/sqlwarden/sqlwarden/commit/3f1ad840a755bf27bd273b35b1854f611ed5c7cb))
* **schema:** add lazy DBeaver-style schema navigator foundation with PostgreSQL (SQLW-186) ([f4a42ec](https://github.com/sqlwarden/sqlwarden/commit/f4a42ec54131b153dbcf4064f8c8eba93b90835d))
* **schema:** add lazy navigator for PostgreSQL-compatible engines (SQLW-187) ([6d0152f](https://github.com/sqlwarden/sqlwarden/commit/6d0152f2eef550c3698048c6d4ed7e7c04f3d57e))
* **schema:** add lazy navigator for SQLite, SQL Server, and Oracle (SQLW-189) ([d4a5e59](https://github.com/sqlwarden/sqlwarden/commit/d4a5e591e3d4734b4b6f5beaa10a4ab50237fe8d))
* **schema:** add lazy navigator for the MySQL family (SQLW-188) ([41b0f5f](https://github.com/sqlwarden/sqlwarden/commit/41b0f5f8059f510e0bc098ddf908eac39ae4666a))
* **ui:** polish empty states and standardize typography across the app (SQLW-176) ([c896aa3](https://github.com/sqlwarden/sqlwarden/commit/c896aa3b76f6ee5b7d13eb97a15859f8ecf9324a))


### Bug Fixes

* **ide:** show not-connected state instead of snapshot spinner when disconnected (SQLW-179) ([ac2b78c](https://github.com/sqlwarden/sqlwarden/commit/ac2b78c8d300498b53b0507352356055c281c2cd))
* **ide:** stop per-keystroke sequence fetches and debounce schema filter (SQLW-174) ([77f636a](https://github.com/sqlwarden/sqlwarden/commit/77f636a6de375eead7c6231cc0371b995ac6c972))
* **release:** align prerelease notes with stable releases (SQLW-178) ([3a433e8](https://github.com/sqlwarden/sqlwarden/commit/3a433e8c53887aba4aecd1b84c878dc007b703cb))


### Documentation

* add CLA with PR enforcement and trademark notice (SQLW-140) ([1ef38c5](https://github.com/sqlwarden/sqlwarden/commit/1ef38c569515e158a6cbc8be0e306868ab44fd50))
* adopt AGPLv3 and refresh project documentation (SQLW-140) ([58fe3c6](https://github.com/sqlwarden/sqlwarden/commit/58fe3c69d622b73755676c9234259a931784e24f))
* document the lazy schema navigator architecture (SQLW-190) ([ad1f882](https://github.com/sqlwarden/sqlwarden/commit/ad1f882082dc3f05be75a9e0c4a72ece1da1379b))
* state that the AGPL covers the full repository history (SQLW-140) ([520b16b](https://github.com/sqlwarden/sqlwarden/commit/520b16b965718040cf40324bae26b45a3d33af71))


### Code Refactoring

* **schema:** remove legacy directory inspection and snapshot sync settings (SQLW-190) ([771e9df](https://github.com/sqlwarden/sqlwarden/commit/771e9df014ad2618b344af3ba08c17e7e2a55764))

## [0.9.3](https://github.com/sqlwarden/sqlwarden/compare/v0.9.2...v0.9.3) (2026-09-16)


### Features

* **release:** support release candidates (SQLW-173) ([23b6fd1](https://github.com/sqlwarden/sqlwarden/commit/23b6fd1b084f2e32f0a4743376ca0e27d225e774))


### Bug Fixes

* **ide:** second user feedback round UI changes implementation, details in the ticket (SQLW-171) ([829e25e](https://github.com/sqlwarden/sqlwarden/commit/829e25ed7b8d759c79f76cdd11e52df6cba8d67f))

## [0.9.2](https://github.com/sqlwarden/sqlwarden/compare/v0.9.1...v0.9.2) (2026-09-15)


### Features

* **ide:** add hovered Run/Explain buttons on query segments (SQLW-142) ([2cec354](https://github.com/sqlwarden/sqlwarden/commit/2cec35420c8145e4d839a89d82849915629e1b80))
* **ide:** initial user feedback round UI fixes (SQLW-149) ([ee48084](https://github.com/sqlwarden/sqlwarden/commit/ee4808476ee210d17e15edbe1c07b7ede6418166))
* **ide:** lazy load schema tree and objects (SQLW-132) ([65c794e](https://github.com/sqlwarden/sqlwarden/commit/65c794e3ab82ea83c200c2c394126ec8e31a3c7e))


### Bug Fixes

* gofmt instance_settings.go and drop narration comments (SQLW-150) ([7f53c05](https://github.com/sqlwarden/sqlwarden/commit/7f53c050dbfb0791ec2e7ead40234d324e86cf42))
* preserve PL/SQL block terminators and stabilize flaky ConnectionDialog test ([ba26910](https://github.com/sqlwarden/sqlwarden/commit/ba269107545878a80ad33089f353bcb6c1560b98))
* resolve GitHub code-quality scan findings (SQLW-150) ([f05661d](https://github.com/sqlwarden/sqlwarden/commit/f05661db398cd8b55eef5acf1091cd7c0e62af01))

## [0.9.1](https://github.com/sqlwarden/sqlwarden/compare/v0.9.0...v0.9.1) (2026-09-11)


### Features

* **engine:** add HasDefinition capability flag and expand on-demand DDL coverage (SQLW-137) ([88ec93f](https://github.com/sqlwarden/sqlwarden/commit/88ec93f79724126f42d9a9295a6fd5269af3a06b))
* **engine:** reconstruct DDL for object kinds without a native definition source (SQLW-138) ([55bde33](https://github.com/sqlwarden/sqlwarden/commit/55bde333b9b873296af02db82191d660c6ea9778))
* **ide:** explorer sidebar split view layout in IDE (SQLW-136) ([3329027](https://github.com/sqlwarden/sqlwarden/commit/3329027f779a72529b713ab7bc66f178545b97ce))
* **ide:** reuse shared DataGrid component in results, object viewer, and CSV table (SQLW-141) ([d269dd1](https://github.com/sqlwarden/sqlwarden/commit/d269dd1d091f140d5c09a3e7aab81e8b638f4e6e))
* **ui:** unify dropdowns, polish IDE editor/files UX (SQLW-134) ([9b4072f](https://github.com/sqlwarden/sqlwarden/commit/9b4072fdc5ff8d5545459056ae1715813c77def4))


### Bug Fixes

* **engine:** dedupe duplicate schema object refs so postgres schema refresh doesn't 500 (SQLW-135) ([3e460a5](https://github.com/sqlwarden/sqlwarden/commit/3e460a565d37751dc18803c1e54cc982f403804c))
* **release:** publish multi-arch Docker images (SQLW-144) ([bbff3bc](https://github.com/sqlwarden/sqlwarden/commit/bbff3bc5cf53d818149f840f787524f0a09845e6))

## [0.9.0](https://github.com/sqlwarden/sqlwarden/compare/v0.8.0...v0.9.0) (2026-09-10)


### Features

* **auth:** match setup page design and copy to login ([2732286](https://github.com/sqlwarden/sqlwarden/commit/2732286560029a351bb80df753e8498fb1a1b214))
* **connection:** SSH tunnel support for network engines (SQLW-115) ([3306d18](https://github.com/sqlwarden/sqlwarden/commit/3306d1820911c68d029ae1f8d90363967b7f0961))
* **connection:** TLS config for network engines (SQLW-114) ([581c186](https://github.com/sqlwarden/sqlwarden/commit/581c1869b1972aee3ce388dbd0cae252c73ff598))
* **editor:** add structured DDL actions, SQL generation, and DML row counts ([#47](https://github.com/sqlwarden/sqlwarden/issues/47)) ([ee87430](https://github.com/sqlwarden/sqlwarden/commit/ee87430f9412b2bbf66ffaebdf47652f39faa66d))
* **engine:** add additional ui ddl, schema objects, autocomplete features for oracle (SQLW-113) ([5048d3f](https://github.com/sqlwarden/sqlwarden/commit/5048d3f76a5a57dafa346d4bc0bf906321b15492))
* **engine:** add CockroachDB engine (SQLW-120) ([75e28e4](https://github.com/sqlwarden/sqlwarden/commit/75e28e4b06fbf487616ee2a48c2385aa05037adb))
* **engine:** add MariaDB engine with native sequences (SQLW-119) ([d41ee97](https://github.com/sqlwarden/sqlwarden/commit/d41ee977faba707c57131a6be2af2851db156797))
* **engine:** add SQL Server engine (SQLW-126) ([920dcda](https://github.com/sqlwarden/sqlwarden/commit/920dcda8a908b1410ecefacec3b85853769b1ca9))
* **engine:** add Supabase engine (SQLW-117) ([a6a2ebb](https://github.com/sqlwarden/sqlwarden/commit/a6a2ebbfd42932f5b7a445baca3418686077bfa5))
* **engine:** add support for Oracle database engine (SQLW-103) ([#61](https://github.com/sqlwarden/sqlwarden/issues/61)) ([2151993](https://github.com/sqlwarden/sqlwarden/commit/215199323d07956ff5b771f89df3699ef252759d))
* **engine:** add TiDB engine (SQLW-121) ([6042348](https://github.com/sqlwarden/sqlwarden/commit/60423480f0519b94a23921fe48ecf4deb68af960))
* **engine:** add YugabyteDB engine (SQLW-122) ([b828c71](https://github.com/sqlwarden/sqlwarden/commit/b828c711a1453e950e5a589694b386b7d70504c3))
* **engine:** expand postgresql and mysql schema browsing and editing in the UI (SQLW-129) ([d8b2541](https://github.com/sqlwarden/sqlwarden/commit/d8b2541ba642e89b941b3d529f4b32491b148b16))
* **engine:** expand supported column types for each engine and custom column type for certain engines (SQLW-133) ([933e37d](https://github.com/sqlwarden/sqlwarden/commit/933e37dea11dd23a1ef42fad9d5bbf5096d6a885))
* **engine:** implement Neon engine with TLS and cold-start retry (SQLW-118) ([213f9b8](https://github.com/sqlwarden/sqlwarden/commit/213f9b85ee35bbc48035749f82ebdcd406069e18))
* **engine:** robust SQLite engine with strict parsing, classification, safety, and semantic completion (SQLW-105) ([dfb82cc](https://github.com/sqlwarden/sqlwarden/commit/dfb82ccd817a238395cfb13859d829e6c71641fd))
* **ide:** add EXPLAIN/EXPLAIN ANALYZE with backend-validated wrapping (SQLW-93) ([a0e26f0](https://github.com/sqlwarden/sqlwarden/commit/a0e26f0264c62c696f73b6cc97b1081512407b5c))
* **ide:** add query history and favorites (SQLW-19) ([7b8a4d8](https://github.com/sqlwarden/sqlwarden/commit/7b8a4d8b921c935c41368e2403fa2bfcd9dc3094))
* **ide:** add results panel scope modes (shared/per-connection/per-editor) (SQLW-90) ([40d221b](https://github.com/sqlwarden/sqlwarden/commit/40d221b81a332ddbc496e37927e52b41daeb603f))
* **ide:** add results tab context menu with pin and close-scope actions (SQLW-86) ([2042866](https://github.com/sqlwarden/sqlwarden/commit/2042866311d12eca4d6d8ac9d4080a8ac367b42f))
* **ide:** add SQL editor context menu with clipboard, run, and favorite actions (SQLW-82) ([3b836f4](https://github.com/sqlwarden/sqlwarden/commit/3b836f4c519eaf79dddb62cfd547fdc3534cc0ab))
* **ide:** add two transaction modes - auto vs manual - for supported drivers when running query from IDE (SQLW-62) ([5226759](https://github.com/sqlwarden/sqlwarden/commit/52267596cf162f9b1443fa096ea3a85710fa939a))
* **ide:** add workspace file content search ([bddbc62](https://github.com/sqlwarden/sqlwarden/commit/bddbc62ef5efdb43e70969f4f0286016f7bf03a7))
* **ide:** appearance settings dialog, retire UI Lab (SQLW-98) ([451f621](https://github.com/sqlwarden/sqlwarden/commit/451f62118f6c1a43cdb79c152d7cd08aeea835ed))
* **ide:** autocomplete enhancements (SQLW-99) ([a26e5b5](https://github.com/sqlwarden/sqlwarden/commit/a26e5b54517f7a018f0d24ac8d38daf46665f86d))
* **ide:** drop monospace font in results view, fix header seam, add query dialog (SQLW-87) ([f36591f](https://github.com/sqlwarden/sqlwarden/commit/f36591f833c5a5bc08eb22f48a0e1404a54fbe64))
* **ide:** IDE UI/UX overhaul and polish (SQLW-89) ([#58](https://github.com/sqlwarden/sqlwarden/issues/58)) ([365bf13](https://github.com/sqlwarden/sqlwarden/commit/365bf1399e1ad25f45a04082fcdc71b30e3f0c62))
* **ide:** show approximate row count beside tables in schema explorer (SQLW-92) ([c25b431](https://github.com/sqlwarden/sqlwarden/commit/c25b431ed761e01d0166c94a2255817e426944d3))
* **ide:** support running all statements in the SQL console (SQLW-2) ([50b6923](https://github.com/sqlwarden/sqlwarden/commit/50b69235ac387e80c32af3fc4b3a9e8ceb168d4b))
* **ide:** tab query results by run (SQLW-81) ([0498a7b](https://github.com/sqlwarden/sqlwarden/commit/0498a7bdbcaf86baa821edf2df3b54a029756ec7))
* **ide:** warn before running unsafe UPDATE/DELETE queries ([e6198d5](https://github.com/sqlwarden/sqlwarden/commit/e6198d5ae0c7633c8f43252f0c3ce0b474ca58b9))
* **ui:** ui/ux polish for IDE (SQLW-89) ([446a25e](https://github.com/sqlwarden/sqlwarden/commit/446a25ef92073159a833d72bdaadf8fcf795daa4))


### Bug Fixes

* **autocomplete:** improve ranking, aliases, and CTE completion ([#49](https://github.com/sqlwarden/sqlwarden/issues/49)) ([0a6ba89](https://github.com/sqlwarden/sqlwarden/commit/0a6ba89040c615234c682d8ea9fddb1da05aa452))
* **build:** bump Go toolchain to 1.26.6 to resolve govulncheck failures ([7acb61e](https://github.com/sqlwarden/sqlwarden/commit/7acb61eab07b2029e5144467cda591259f239d04))
* **ci:** unblock build, gofmt, and codeql checks on the ide-features branch ([1dacf8f](https://github.com/sqlwarden/sqlwarden/commit/1dacf8f4202218efe678f32a6e9bcc111c2f6256))
* **docker:** build and serve the SQLWarden frontend ([#50](https://github.com/sqlwarden/sqlwarden/issues/50)) ([dc8ff07](https://github.com/sqlwarden/sqlwarden/commit/dc8ff0713a08eebbe13a68040612d6952ba83800))
* **docker:** embed frontend assets in image ([dc8ff07](https://github.com/sqlwarden/sqlwarden/commit/dc8ff0713a08eebbe13a68040612d6952ba83800))
* **engine:** collapse overloaded postgres functions into one schema entry ([c856d38](https://github.com/sqlwarden/sqlwarden/commit/c856d385c2cede9746cbc8e853ba674cae801235))
* **ui:** resolve design audit findings across IDE, admin, and workspace screens (SQLW-84) ([fe76090](https://github.com/sqlwarden/sqlwarden/commit/fe760904df2e6cb9dc8697f741ea4100b6047cf1))


### Performance Improvements

* **engine:** lazy MySQL DDL via DefinitionInspector (SQLW-110) ([40d06d3](https://github.com/sqlwarden/sqlwarden/commit/40d06d37d0bff38aa239fe7811d6b2d136265dc5))
* **engine:** lazy PostgreSQL DDL via DefinitionInspector (SQLW-109) ([f33ea80](https://github.com/sqlwarden/sqlwarden/commit/f33ea8060d78a878e136b4fbb33c808bfcbc271f))


### Documentation

* add trademark notice for vendor database logos (SQLW-125) ([856346e](https://github.com/sqlwarden/sqlwarden/commit/856346ea90806e0d815bf44c0a4495364384878c))


### Code Refactoring

* **engine:** export postgres/mysql drivers and decompose catalog inspection for compatible-engine reuse (SQLW-116) ([d8bd99a](https://github.com/sqlwarden/sqlwarden/commit/d8bd99a906a27a5ee6f8326d2ef32f70ac7584b0))

## [0.8.0](https://github.com/sqlwarden/sqlwarden/compare/v0.7.0...v0.8.0) (2026-08-13)


### Features

* advance SQLWarden branding, configuration, autocomplete, and database foundations ([#46](https://github.com/sqlwarden/sqlwarden/issues/46)) ([4c6535a](https://github.com/sqlwarden/sqlwarden/commit/4c6535ae86363ef2a505d717a8bee3ed015b2019))
* **dbengine:** add relationship graph types and inspector capability ([ba05c56](https://github.com/sqlwarden/sqlwarden/commit/ba05c5689a3058b8a2750315b2419bb458673b65))
* **dbengine:** expose object ddl, definitions, and driver attributes in schema inspectors ([557422d](https://github.com/sqlwarden/sqlwarden/commit/557422d9f4f02e7c9bb465bafc13b1e00d71ba38))
* **dbengine:** implement mysql InspectRelationships ([259675f](https://github.com/sqlwarden/sqlwarden/commit/259675f9673a2f9ff87c3f1897ebaca94be2f0e4))
* **dbengine:** implement postgres InspectRelationships ([cdf1cf5](https://github.com/sqlwarden/sqlwarden/commit/cdf1cf561609fa68154aec618f17aefd250f3513))
* **dbengine:** implement sqlite InspectRelationships ([6e301a4](https://github.com/sqlwarden/sqlwarden/commit/6e301a455bb230b043f87c2e94a99a401ba4cf3a))
* **dbengine:** populate postgres index columns ([1bf71cf](https://github.com/sqlwarden/sqlwarden/commit/1bf71cff88a666f3e42eece5a5ad1a9ed128dd2f))
* **exports:** add export UI, job panel, and multi-statement guard ([373f69b](https://github.com/sqlwarden/sqlwarden/commit/373f69b60a8cbfd2dd2ac562109a8cf761796d9c))
* **exports:** add query export workflow ([8f7bca2](https://github.com/sqlwarden/sqlwarden/commit/8f7bca263f5d8c6b86655c2ab26fcc9ea9e1e924))
* **ide:** add 'View in diagram' from the object-detail tab ([6a906fb](https://github.com/sqlwarden/sqlwarden/commit/6a906fbb4a61ee89e74f7f974d291f3117c4b4ef))
* **ide:** add detail viewer tab for table and view objects ([fe12375](https://github.com/sqlwarden/sqlwarden/commit/fe12375eb90656718122cb0e006d1ef0ec1669db))
* **ide:** add diagram layout persistence ([be75ed1](https://github.com/sqlwarden/sqlwarden/commit/be75ed1a988a907b60c37c73b36f8b04e05f2fb3))
* **ide:** add diagram tab kind and factory ([112fa80](https://github.com/sqlwarden/sqlwarden/commit/112fa80779f487ff3c43c86bb872a0c5c554d3fc))
* **ide:** add per-driver diagram hooks registry ([48c0cf1](https://github.com/sqlwarden/sqlwarden/commit/48c0cf1e1939a72cd9c0e3a22fccd10f3382d2e8))
* **ide:** add pure diagram model (seed, hub, neighbors, sizing) ([ffc8b8e](https://github.com/sqlwarden/sqlwarden/commit/ffc8b8e5afa9ecd18ed0463a5ca42a53bd73a242))
* **ide:** add react-flow + elkjs deps and layout wrapper ([65dbe87](https://github.com/sqlwarden/sqlwarden/commit/65dbe8754e3e15faaf67f9e5dd20b7685b2d9c99))
* **ide:** add relationships api types and query options ([1225a19](https://github.com/sqlwarden/sqlwarden/commit/1225a19c6344d9f8b367505c6ef2e2cb51cc80e1))
* **ide:** add schema-diagram entry points gated on capability ([269a369](https://github.com/sqlwarden/sqlwarden/commit/269a3697e96e21e2e5e01f3b96a77e13ef79f59b))
* **ide:** add tooltips to icon-only IDE controls ([4daf14c](https://github.com/sqlwarden/sqlwarden/commit/4daf14c813396ad7aee26f70dcb78d6e857b7ca8))
* **ide:** click a table to highlight its relations and dim the rest ([61d25d1](https://github.com/sqlwarden/sqlwarden/commit/61d25d151f2d5ee89dee20e5674698535b22ed54))
* **ide:** crow's-foot cardinality with bezier/orthogonal edge toggle (persisted) ([e1015f1](https://github.com/sqlwarden/sqlwarden/commit/e1015f16695dbe6081dc789d6290f3e95ba8dc55))
* **ide:** export schema diagram as PNG/SVG and copy image to clipboard ([c517de4](https://github.com/sqlwarden/sqlwarden/commit/c517de468f38d8fb6d455299018f36f2739025ff))
* **ide:** in-diagram search to find, add, and focus a table on the canvas ([c9398da](https://github.com/sqlwarden/sqlwarden/commit/c9398da2d593b321010c27dfd206e22a6ae1f359))
* **ide:** keys-only toggle to show just PK/FK columns (persisted) ([4615bed](https://github.com/sqlwarden/sqlwarden/commit/4615bed464e2d4b9ac7f5bc7b0abca173db27c5a))
* **ide:** per-column FK expand handles and depth control for schema diagram ([ec0d574](https://github.com/sqlwarden/sqlwarden/commit/ec0d5746a431a32ffd329787f265cc5e91f9fbb7))
* **ide:** persist and restore diagram working set, depth, and camera across reloads ([918730d](https://github.com/sqlwarden/sqlwarden/commit/918730dd403cdbc7ec5790c254a92c62e8b2a4d8))
* **ide:** polish schema diagram (resizable nodes, remove, drop-in-place, fk hover highlight, cursors) ([6171ee0](https://github.com/sqlwarden/sqlwarden/commit/6171ee08cacf7e2324731a16fcafd47d163d6b5b))
* **ide:** render schema diagram tab with react-flow ([ac3b2be](https://github.com/sqlwarden/sqlwarden/commit/ac3b2be42484a075ad9d864ac74790e2e931cf57))
* **ide:** seed and expand schema diagram transitively across the connected component ([ed3f909](https://github.com/sqlwarden/sqlwarden/commit/ed3f909fe66e14cb4371972735cf4bd1b1b263aa))
* **ide:** show sql source for function, procedure, and trigger objects ([4e8dd7f](https://github.com/sqlwarden/sqlwarden/commit/4e8dd7f0befc6c60249ed2f789f14ad6035c1c8c))
* **jobs:** add persisted background job framework ([3dd5df8](https://github.com/sqlwarden/sqlwarden/commit/3dd5df85f20103c8f6e34959084fc285774b1bad))
* **jobs:** add user-facing job events ([6e36185](https://github.com/sqlwarden/sqlwarden/commit/6e361855d4055dfbc8c3d40e5368dc664e982489))
* **jobs:** enforce singleton maintenance jobs ([df84c39](https://github.com/sqlwarden/sqlwarden/commit/df84c39aac9a32ac3821cce4b8dac3f7df595fd9))
* **ui:** complete cross-surface navigation graph ([3146ceb](https://github.com/sqlwarden/sqlwarden/commit/3146cebfc56c32778e49ed8383843c1dba1024bd))
* **ui:** redesign IDE with new product identity and experimental UI lab ([d12dc63](https://github.com/sqlwarden/sqlwarden/commit/d12dc63557a4d2deebff1ee27e57fa6b3d9f5a62))
* **web:** raise default query cursor page size to 200 ([a6324df](https://github.com/sqlwarden/sqlwarden/commit/a6324df73c0563f6751aee5bcb36b025e69b72ab))
* **web:** serve schema relationships with 501 for unsupported drivers ([4c929ca](https://github.com/sqlwarden/sqlwarden/commit/4c929caadbf5d585f0d350d782eabcb876e1dc36))


### Bug Fixes

* **build:** resolve dependency audit failures ([5aef779](https://github.com/sqlwarden/sqlwarden/commit/5aef779b74dab461dfe2f2751e982d6730a4f366))
* **ide:** guard against null key and index columns in object detail ([1b92058](https://github.com/sqlwarden/sqlwarden/commit/1b92058dd6194f1a2b8114f4c8efe14606107383))
* **ide:** hide export options for non-SQL tabs ([db5fc5c](https://github.com/sqlwarden/sqlwarden/commit/db5fc5caf6bb3465ed46358bc762d677e7abc26b))
* **ide:** lay out full diagram on seed and expand so related tables appear ([294c3c1](https://github.com/sqlwarden/sqlwarden/commit/294c3c17c937ecb2fab31892ddecae261c123090))
* **ide:** make schema-diagram controls follow the app theme in dark mode ([0eb3586](https://github.com/sqlwarden/sqlwarden/commit/0eb358666eddbdc1d2b2c9819d3d02247c1c71e7))
* **ide:** manage diagram nodes via useNodesState to fix drag and stutter ([2bb4019](https://github.com/sqlwarden/sqlwarden/commit/2bb4019490ed9a47bb69606e67203db3b5ad4ae5))
* **ide:** recover expired database sessions ([f058fdb](https://github.com/sqlwarden/sqlwarden/commit/f058fdb07f786ed4861eae531a8111c54a17468d))
* **ide:** refresh node internals so fk edges attach to column handles ([12f297e](https://github.com/sqlwarden/sqlwarden/commit/12f297e50973333759d45beb6af40015f3853205))
* **ide:** remount object/diagram views per tab to avoid cross-connection state bleed ([b6254cb](https://github.com/sqlwarden/sqlwarden/commit/b6254cbc3a5c3157622736ebc29cd0a7e154a71e))
* **ide:** seed diagram after queries succeed and always from depth ([8a4bf48](https://github.com/sqlwarden/sqlwarden/commit/8a4bf487965d873d4a3eb9c829b2acb43560b9da))
* **security:** resolve existing Go CodeQL alerts ([#45](https://github.com/sqlwarden/sqlwarden/issues/45)) ([a2eb083](https://github.com/sqlwarden/sqlwarden/commit/a2eb083396f3f3c75b553dba21d8341725b75e44))


### Documentation

* **project:** require request-aware backend logging ([81e9674](https://github.com/sqlwarden/sqlwarden/commit/81e967409a96aac62978d29aef5e9796c67a0610))
* require abstraction+implementation pattern for per-driver code ([e559f0b](https://github.com/sqlwarden/sqlwarden/commit/e559f0b54f696ea6a97fdc02b1c9f3ff3465e812))


### Code Refactoring

* **frontend:** improve IDE architecture and test coverage ([#44](https://github.com/sqlwarden/sqlwarden/issues/44)) ([ae66f62](https://github.com/sqlwarden/sqlwarden/commit/ae66f62a8834a018d725404cc6639ed8b6145050))
* **ide:** use design-system Tooltip for in-node diagram affordances ([1268fe5](https://github.com/sqlwarden/sqlwarden/commit/1268fe5dc5fcad3feea17fbd0715dc9ea5da154a))
* **ide:** use shadcn Button/ToggleGroup + tokens; expand FK in place without relayout ([6a1a83f](https://github.com/sqlwarden/sqlwarden/commit/6a1a83f8bca8c0d42806a93ac4114153af36bf1a))

## [0.7.0](https://github.com/sqlwarden/sqlwarden/compare/v0.6.2...v0.7.0) (2026-06-29)


### Features

* **http:** compress responses with chi ([508976c](https://github.com/sqlwarden/sqlwarden/commit/508976cb7a67587cabeb334c8cd700af9b73ba22))
* **icons:** add target icon for reveal-active ([10d8dd6](https://github.com/sqlwarden/sqlwarden/commit/10d8dd646c9b41cf3bf5f434f9241fb854990ea7))
* **ide:** add activity-bar sidebar (Files/Connections), resizable file panels, and icon updates ([8ad9103](https://github.com/sqlwarden/sqlwarden/commit/8ad9103180823d6b59c1c7b6dba0c17f4f9b69fb))
* **ide:** auto-scroll results grid while drag-selecting cells ([9682037](https://github.com/sqlwarden/sqlwarden/commit/9682037fa7f2960ddc80e1851edd1fd499d088e9))
* **ide:** close others/right/all from tab menu and prune unneeded soon items ([409e3eb](https://github.com/sqlwarden/sqlwarden/commit/409e3eb9f112d1bba95dc4aa6b4143fece0c619a))
* **ide:** collapse empty environments by default in sidebar ([a50ef03](https://github.com/sqlwarden/sqlwarden/commit/a50ef037a0e4d6a452e0c553f18b8242dff72420))
* **ide:** collapse single schema namespace and tighten tree indent ([b4fff3b](https://github.com/sqlwarden/sqlwarden/commit/b4fff3b77176131ac0ab12d5e31bde04fc57b51b))
* **ide:** compact, horizontally-scrollable sidebar trees ([3c48dc3](https://github.com/sqlwarden/sqlwarden/commit/3c48dc3f2e58286b2676c46e2f7c1081bad77f0e))
* **ide:** connecting/error/connected status indicators on connection rows ([c8253bc](https://github.com/sqlwarden/sqlwarden/commit/c8253bcdf7bddd2b3118a7597e1026b396cd9fb0))
* **ide:** connection-layout preference (flat default / grouped) in Appearance ([747406f](https://github.com/sqlwarden/sqlwarden/commit/747406f4df6c47edfc91045254c1a204bbf8b27d))
* **ide:** custom design-system find/replace panel ([18c5c6c](https://github.com/sqlwarden/sqlwarden/commit/18c5c6c4554ce8db3e5a49848e8eaaf6cde2657c))
* **ide:** drag or double-click schema objects to insert into editor ([4f12b8a](https://github.com/sqlwarden/sqlwarden/commit/4f12b8a0af6bd17bcfb1dd5b560a9810e976d012))
* **ide:** explorer-first sidebar, truncated names, lazy schema expand ([43dadd9](https://github.com/sqlwarden/sqlwarden/commit/43dadd9793b6f9e15883a1b12efc4bfea4046234))
* **ide:** files sidebar context menus on shared primitive ([49756b8](https://github.com/sqlwarden/sqlwarden/commit/49756b85bc3373b4a0136ec86e3f31409b78d678))
* **ide:** flat connection explorer with environment filter ([beb021a](https://github.com/sqlwarden/sqlwarden/commit/beb021a4f1b9c8505f898c77b6b1550f0fdcc20c))
* **ide:** headless useContextMenu hook + tab/workspace/result menu builders ([8cf78f1](https://github.com/sqlwarden/sqlwarden/commit/8cf78f1e761021a60e5d719c3594a7e67011c60e))
* **ide:** highlight active file and connection in explorers ([2a0da02](https://github.com/sqlwarden/sqlwarden/commit/2a0da023fbec1ea92ca1086ed2251537e8f74125))
* **ide:** inline schema explorer in connections panel with raw column types ([24fd9b3](https://github.com/sqlwarden/sqlwarden/commit/24fd9b3891a3932f0506e8cbb31067bc9f14a397))
* **ide:** modern blue palette and midnight-blue dark mode ([fd2b62d](https://github.com/sqlwarden/sqlwarden/commit/fd2b62d4a1b9c761c27914ce873b4a05899459a6))
* **ide:** per-data-type column icons in schema tree ([bdaa7fb](https://github.com/sqlwarden/sqlwarden/commit/bdaa7fbba1a470170489294949151eece5bd6921))
* **ide:** per-database SQL dialect for identifier quoting & qualification ([4e8ae17](https://github.com/sqlwarden/sqlwarden/commit/4e8ae172acc1f7ecbb0ef1ad8d0d7b8152aea0ab))
* **ide:** persist sidebar expansion with collapse-all and reveal controls ([43f2508](https://github.com/sqlwarden/sqlwarden/commit/43f2508e3eefe839dc9874068c10de5b0bd53be0))
* **ide:** persisted explorer expansion state ([736cc13](https://github.com/sqlwarden/sqlwarden/commit/736cc1332ca8b39c5f23ae57fdf068566fe5b507))
* **ide:** prune context menus, add icons, and wire Save As / Open to the side ([2a46867](https://github.com/sqlwarden/sqlwarden/commit/2a4686751edbed6d3e2d6ebbbcbf1d188d5cf958))
* **ide:** reflect auto-connect status in the sidebar on Run ([0d44765](https://github.com/sqlwarden/sqlwarden/commit/0d4476523f7a6ffa9a56a4fc57dd3537780a8722))
* **ide:** reusable context-menu primitive and explorer menu builders ([aad5e03](https://github.com/sqlwarden/sqlwarden/commit/aad5e036dbf0960b582dfe0b68318656984c9833))
* **ide:** scrollable tab bar with overflow chevrons and drag-to-reorder ([318a7e3](https://github.com/sqlwarden/sqlwarden/commit/318a7e3be9d759e9377cbb6e2bbcd18872a7c93e))
* **ide:** split editor into side-by-side and stacked groups ([aecd150](https://github.com/sqlwarden/sqlwarden/commit/aecd150fdcdc944b016151dba95f4fd780a60bdf))
* **ide:** toast when running a query via keyboard without a connection ([ea9a237](https://github.com/sqlwarden/sqlwarden/commit/ea9a2377ee133f0428a465765bc0c2108dd11d4f))
* **ide:** transient connection status state + selector ([14f739a](https://github.com/sqlwarden/sqlwarden/commit/14f739a7e58213fe73901314af85c92e8abb1482))
* **ide:** wire context menus into explorer connections and schema tree ([0ed140d](https://github.com/sqlwarden/sqlwarden/commit/0ed140d9ae66f5f017cedefde97acb3b38807604))
* **ide:** wire context menus into tabs, workspace switcher, and result grid ([4daf14e](https://github.com/sqlwarden/sqlwarden/commit/4daf14e8518bea613df8831e76256c6eb2a5727b))
* **logging:** add structured operational logging ([7b3edfe](https://github.com/sqlwarden/sqlwarden/commit/7b3edfe15f8b6295d10de6198d4a804c0cb3c2bf))
* **logging:** record connection test outcomes ([a7efa65](https://github.com/sqlwarden/sqlwarden/commit/a7efa65f7ddcbde0fa6ba3a1e4e85eb26b7be70d))
* **query:** add driver cursor foundation ([049af4e](https://github.com/sqlwarden/sqlwarden/commit/049af4e23d69dc5b315c4c73e6ef957f12e55d58))
* **query:** add gosqlx parser provider ([361296a](https://github.com/sqlwarden/sqlwarden/commit/361296a6dbfb18811379fb50bc36962a3177de64))
* **query:** add HTTP query sessions ([bdc901a](https://github.com/sqlwarden/sqlwarden/commit/bdc901ae12aa1e7d0539bf21db4fab7374cb8aa5))
* **query:** add query capability abstraction ([673bf04](https://github.com/sqlwarden/sqlwarden/commit/673bf0457dc859ed42bfd7ac05a7c58ad3cb44a5))
* **query:** bound interactive result sets ([721b0f1](https://github.com/sqlwarden/sqlwarden/commit/721b0f12a5c6150a0087940690c54d2631f81e59))
* **query:** support cursor-backed IDE results ([6a87e0e](https://github.com/sqlwarden/sqlwarden/commit/6a87e0ecb88549a2cfe2f678569ca5ed01bf4fa8))
* **schema:** add structured introspection logging ([8c5d46d](https://github.com/sqlwarden/sqlwarden/commit/8c5d46d1fc212ef9e86848ed5d33fde967ede78a))
* **schema:** driver-declared object groups; categorized tree with functions, sequences, matviews & triggers ([c62c52f](https://github.com/sqlwarden/sqlwarden/commit/c62c52ff8f4ffa1d381c5c9b361d5bb0ae8e334c))
* **schema:** two-tier capability-driven introspection with lazy-loaded object detail ([99c8266](https://github.com/sqlwarden/sqlwarden/commit/99c8266e970b043ca83aa310791c1e36496c92f6))


### Bug Fixes

* **deps:** upgrade pgx for placeholder sanitization ([7538c01](https://github.com/sqlwarden/sqlwarden/commit/7538c01e543bac6571e80b66b150c5115a39dcbb))
* **ide:** allow collapsing schema nodes while a filter is active ([f9544eb](https://github.com/sqlwarden/sqlwarden/commit/f9544ebbcf8c746654d358eaf4cb3f6f8f7043f8))
* **ide:** avoid duplicate codemirror state packages ([8dc52c3](https://github.com/sqlwarden/sqlwarden/commit/8dc52c3f64a4b9690a198124f25f46cc58e2d95b))
* **ide:** prioritize column name over type in schema rows ([696ff08](https://github.com/sqlwarden/sqlwarden/commit/696ff08d4a4eb1c7baed24ddf36902d5ae2ea769))
* **ide:** respect editor font in VS Code themes and default to SQLWarden themes ([9354ce5](https://github.com/sqlwarden/sqlwarden/commit/9354ce51564d9214b96603354b2d20b5095720e6))
* **query:** align completion request with schema catalog ([2a7c090](https://github.com/sqlwarden/sqlwarden/commit/2a7c09047ae7c2a506694c3d7d2865d1841a7284))
* **web:** set Cache-Control no-store on API responses ([39a1881](https://github.com/sqlwarden/sqlwarden/commit/39a1881d48bf12a995a54b387517c22c83404e3e))


### Performance Improvements

* **ide:** share a single context menu instance across the IDE ([d8090eb](https://github.com/sqlwarden/sqlwarden/commit/d8090eb3864b5c0d4f58749674d39a1b9fa43d27))
* **ide:** virtualize results table rows ([40d6661](https://github.com/sqlwarden/sqlwarden/commit/40d6661165b56be22e1ee9d24e6f2bccb4c2c7cf))


### Documentation

* **architecture:** document engine cursor behavior ([49f4c89](https://github.com/sqlwarden/sqlwarden/commit/49f4c89a00bd8a9e4f8492df5cdb99716d48d659))
* **claude:** require self-contained code comments, not change narration ([dcea023](https://github.com/sqlwarden/sqlwarden/commit/dcea023c1e60fb69fce3e21fafe12533e1225e3f))
* **config:** simplify server configuration ([b35a8c5](https://github.com/sqlwarden/sqlwarden/commit/b35a8c553e36ea94478dd79863fc60ff0043e5e4))
* **go:** add package comments ([626714e](https://github.com/sqlwarden/sqlwarden/commit/626714ea0ada9dd225badb67cde1b6587b2c1709))
* **query:** document HTTP query sessions ([0a1fef0](https://github.com/sqlwarden/sqlwarden/commit/0a1fef0c628f33df9b271af47a436a81e2b492ad))


### Code Refactoring

* **access:** clarify authorization cache naming ([385487d](https://github.com/sqlwarden/sqlwarden/commit/385487dc0540296ac230f07fe809f5bb4724069b))
* **dbengine:** introduce engine/Connection abstraction; relocate schema, sql, and cursor domains ([2a74752](https://github.com/sqlwarden/sqlwarden/commit/2a747523485d04acf57808db5c41af6a9ba1ad06))
* **dbengine:** merge driver package into dbengine; engines under dbengine/engines ([4a437b0](https://github.com/sqlwarden/sqlwarden/commit/4a437b0490a6b2bac86655cc3e495ed85fe93b18))
* **dbengine:** rename dbsql to cursor and add package/godoc documentation ([78f3848](https://github.com/sqlwarden/sqlwarden/commit/78f38482a08a56443f7bca4eabc95d47add4731f))
* **dbengine:** single registry returning a non-connected driver; drivers implement SQL capabilities directly ([3bd9dc4](https://github.com/sqlwarden/sqlwarden/commit/3bd9dc4b0bd02fe3c2ad84e43df6824646cd310b))
* **dbengine:** split engine capabilities by file ([25efe92](https://github.com/sqlwarden/sqlwarden/commit/25efe92e70832d61940bcb096aa37fb8a9c2e502))
* **dbengine:** split sqlquery into per-capability packages (classifier/parser/rewriter/completer) ([28b4fd2](https://github.com/sqlwarden/sqlwarden/commit/28b4fd2ba8c708837b5925e9c3c46583789c1359))
* **ide:** extract pure nextCell grid-nav helper ([a44acfe](https://github.com/sqlwarden/sqlwarden/commit/a44acfe7438a45064f9131cb7b4164ec4539fdad))
* **ide:** remove reveal-active and collapse-all explorer controls ([e207f0f](https://github.com/sqlwarden/sqlwarden/commit/e207f0fd986682c05bcea2e48fc1e546e50dbd39))
* **query:** rename HTTP query sessions to cursors ([e03ed15](https://github.com/sqlwarden/sqlwarden/commit/e03ed157a790a9901b632ce230ed8924c0a0aebb))
* **query:** rename query cursor driver interface ([4aab748](https://github.com/sqlwarden/sqlwarden/commit/4aab748c0e5ff9d4be7bdaddc08b766042ab0a6b))
* **schema:** rename introspection contract to inspection spec ([20ddcc9](https://github.com/sqlwarden/sqlwarden/commit/20ddcc9a042f6c268b27f802b873b268c54f1f42))
* **schema:** split app service from engine metadata ([e7aa21e](https://github.com/sqlwarden/sqlwarden/commit/e7aa21e70fd3ff86d59f7fb63c886f9ddb77bcf1))

## [0.6.2](https://github.com/sqlwarden/sqlwarden/compare/v0.6.1...v0.6.2) (2026-06-16)


### Bug Fixes

* **release:** run frontend GoReleaser hooks through shell ([48df494](https://github.com/sqlwarden/sqlwarden/commit/48df49406e50a483e7e2df8bcab3630ca30a3fc3))

## [0.6.1](https://github.com/sqlwarden/sqlwarden/compare/v0.6.0...v0.6.1) (2026-06-16)


### Bug Fixes

* **release:** bundle frontend assets in GoReleaser binaries ([665a5fc](https://github.com/sqlwarden/sqlwarden/commit/665a5fc00d274695691801a20a423ecd43d81808))

## [0.6.0](https://github.com/sqlwarden/sqlwarden/compare/v0.5.0...v0.6.0) (2026-06-12)


### Features

* **access:** add Casbin RBAC enforcer with bun adapter ([b199f2e](https://github.com/sqlwarden/sqlwarden/commit/b199f2e7e1d1e45eda1fbc94cf564f9a4cea06a2))
* **access:** add permissions registry ([59260bf](https://github.com/sqlwarden/sqlwarden/commit/59260bfd756683f6619c6716b5978277a895f912))
* **access:** replace casbin with custom enforcer + memory cache ([f3fad07](https://github.com/sqlwarden/sqlwarden/commit/f3fad07d1da529705df24f875ea6b10dcc7c7827))
* **account:** add profile and password settings ([618222c](https://github.com/sqlwarden/sqlwarden/commit/618222cc5e3d44fac42de74949363de950f22ced))
* add org members baseline principal ([6259101](https://github.com/sqlwarden/sqlwarden/commit/625910182051a8740e51c50e2f01467bfcd8de3e))
* add org user and team context pages ([927fecd](https://github.com/sqlwarden/sqlwarden/commit/927fecd6b3e02b618bbb5f79e7d110645aeeeec0))
* add role management pages ([f27dc2f](https://github.com/sqlwarden/sqlwarden/commit/f27dc2f2357fe250812219af68464a43e85cd946))
* add scoped route pending states ([17b838b](https://github.com/sqlwarden/sqlwarden/commit/17b838bdc73105d786b3c906d938a2b6a8d29215))
* **api:** add auth handlers (register, login, refresh, logout) ([2bb944e](https://github.com/sqlwarden/sqlwarden/commit/2bb944ecb71832c6f5aeb2096796559a198bc8dd))
* **api:** add exact workspace policy id filters ([3d70a5b](https://github.com/sqlwarden/sqlwarden/commit/3d70a5b8281a75fca3f9446025d3cc64a88fd725))
* **api:** add instance admin system with setup endpoint and org creation gate ([faffc1a](https://github.com/sqlwarden/sqlwarden/commit/faffc1a5b038dfa96d5b4126ed4ff7f9fe102899))
* **api:** add instance organization list ([7a7254a](https://github.com/sqlwarden/sqlwarden/commit/7a7254ada9ee18013ada6a1d91c7ca80ff406924))
* **api:** add org management handlers ([3fe69e5](https://github.com/sqlwarden/sqlwarden/commit/3fe69e5fea4b7d8fa5e1dc41136c8d2572fdc27a))
* **api:** add org member and team discovery queries ([6dc891e](https://github.com/sqlwarden/sqlwarden/commit/6dc891ef4f54490fb2213019cd43069e4c3ca314))
* **api:** add org policy endpoints ([6f84993](https://github.com/sqlwarden/sqlwarden/commit/6f84993bae9f134dee5dc0ba2426181f7490dfad))
* **api:** add personal spaces feature gate ([f4614e2](https://github.com/sqlwarden/sqlwarden/commit/f4614e22f9d1852f27df4c0ec278900b38e66792))
* **api:** add shared list query parsing ([05c66dc](https://github.com/sqlwarden/sqlwarden/commit/05c66dce99212134b1e659bded9c46edf399a7e8))
* **api:** add team, workspace, connection, role handlers and grant reaper ([433c510](https://github.com/sqlwarden/sqlwarden/commit/433c510cd944be27943ff29c5cd83847f7ee42ca))
* **api:** add ui-ready connection list queries ([1534cf5](https://github.com/sqlwarden/sqlwarden/commit/1534cf5106ecd301c67b83399830b0b8731128a9))
* **api:** add ui-ready workspace policy list queries ([c26a325](https://github.com/sqlwarden/sqlwarden/commit/c26a325296a066b8aabbf0c915eed4b6ad8cc23a))
* **api:** add v1 auth middleware and context helpers ([0741200](https://github.com/sqlwarden/sqlwarden/commit/07412002df4a83633cbdba4d936139ee50233c42))
* **api:** add workspace and environment discovery queries ([f9010f4](https://github.com/sqlwarden/sqlwarden/commit/f9010f4de072ec6ffc23538c75b3e76e51509147))
* **api:** add workspace-scoped role management endpoints, grant org:admin policy:modify ([1e25980](https://github.com/sqlwarden/sqlwarden/commit/1e2598075882368d702ae0b8c6dbb320abbdab94))
* **api:** additional api routes, patch endpoints, and fix testcontainer tests ([bae44b4](https://github.com/sqlwarden/sqlwarden/commit/bae44b4d251f7e5f13e8e56a1fe4450927d50075))
* **api:** align me list contracts with org routes ([c67cba8](https://github.com/sqlwarden/sqlwarden/commit/c67cba818d621d569e2a3e6cb79e0d2a4f45f175))
* **api:** complete RBAC overhaul — int64 IDs, custom enforcer, environments, policy endpoints, full test coverage ([41cc7fe](https://github.com/sqlwarden/sqlwarden/commit/41cc7fef41cd3a1ec49a773d1469dffdeed5ad3f))
* **api:** consolidate per-resource /access into single /policies endpoint ([925767c](https://github.com/sqlwarden/sqlwarden/commit/925767cfacba43722e529839ae1dce017f147fb6))
* **api:** enrich policy payloads for ui ([4c39a2b](https://github.com/sqlwarden/sqlwarden/commit/4c39a2b11d7e2b78726b60437cadda9ac07a0718))
* **api:** expose effective permissions ([89893ce](https://github.com/sqlwarden/sqlwarden/commit/89893ceca8a9553aa613b8df4365500b8ad301cf))
* **api:** freeze bootstrap contract for ui ([835b067](https://github.com/sqlwarden/sqlwarden/commit/835b067d71f6f3d100625dc89c0e08eab4a79bdf))
* **api:** implement transactions where necessary with regression tests ([a5d1e31](https://github.com/sqlwarden/sqlwarden/commit/a5d1e3129f00bbf1e105838c17bc1b92f3b94783))
* **api:** paginate account org list ([fd277e7](https://github.com/sqlwarden/sqlwarden/commit/fd277e7492e0c1cadecc7d9edab45a44c7b41dda))
* **api:** paginate org and workspace role lists ([d8d460c](https://github.com/sqlwarden/sqlwarden/commit/d8d460c167e171be3f71c6f7b3c8793a93272157))
* **api:** paginate team members and instance admins ([cf37bcc](https://github.com/sqlwarden/sqlwarden/commit/cf37bcce2c219d14403ad3c36ef679a7b720fa71))
* **api:** rename /user routes to /account for terminology consistency ([4ada84d](https://github.com/sqlwarden/sqlwarden/commit/4ada84de1556f0a7ed54871109880e69aeaf3f9e))
* **api:** resolve organization lifecycle for ui ([27f4a65](https://github.com/sqlwarden/sqlwarden/commit/27f4a6552d3706dfdfefbdd1260d76e2227ae94c))
* **api:** rewrite context and middleware_v1 for new RBAC schema ([7176e08](https://github.com/sqlwarden/sqlwarden/commit/7176e080b7830a9812d23fb980c47a29731d4d12))
* **api:** standardize error responses ([fcd4575](https://github.com/sqlwarden/sqlwarden/commit/fcd4575b8d007a4de6751f736aca0652f0e1bec3))
* **api:** support direct permission bindings on workspace/environment/connection access endpoints ([a54b808](https://github.com/sqlwarden/sqlwarden/commit/a54b80847c240f6e1dd2c0711643fbe6cf3ba836))
* **api:** support granting multiple permissions in a single access policy request ([3faf1ae](https://github.com/sqlwarden/sqlwarden/commit/3faf1ae1d6ee52912c67bf4f402f5a2e40f988ee))
* **api:** unify list contracts across org resources ([00e115b](https://github.com/sqlwarden/sqlwarden/commit/00e115be0d268134917e176f38be0e4e8cee6278))
* **api:** update auth handlers for int64 account IDs ([69c8164](https://github.com/sqlwarden/sqlwarden/commit/69c81647587257ad1bd793683e80509d6e2beaee))
* **api:** update org and member handlers for new schema ([9c80793](https://github.com/sqlwarden/sqlwarden/commit/9c80793e6f2fd609e67d6c5509bc92543764dade))
* **api:** update team handlers for int64 IDs ([c462f71](https://github.com/sqlwarden/sqlwarden/commit/c462f71e4909c6a4ce00c23f25338a0301cd012d))
* **api:** update workspace handlers for new schema, remove reaper ([9d49c3a](https://github.com/sqlwarden/sqlwarden/commit/9d49c3a2d177b0b43bc5132897b84ffef88cfe1f))
* **api:** wire access/connection/encrypt deps, remove demo routes ([6640464](https://github.com/sqlwarden/sqlwarden/commit/6640464345df18acf7acc18d4148c75c943b3485))
* **api:** wrap workspace file list responses ([bc2d9f2](https://github.com/sqlwarden/sqlwarden/commit/bc2d9f2ed5646e9553105917cd8d96c714179a9e))
* **auth:** add revocable account sessions ([6cfd1bd](https://github.com/sqlwarden/sqlwarden/commit/6cfd1bd7610dd6719c73959b16e21f13ed617249))
* **auth:** make access token ttl configurable ([51c5a84](https://github.com/sqlwarden/sqlwarden/commit/51c5a84aad265a57dfeb153d1d893627a58b2319))
* **connection:** add live session manager with TTL reaper ([b52b313](https://github.com/sqlwarden/sqlwarden/commit/b52b313193cf43f4c7a87454249b09c2cb2ecdbe))
* **database:** add account, tenant, team, workspace, connection, token, role, and grant models ([bbbb264](https://github.com/sqlwarden/sqlwarden/commit/bbbb2640b16edd92e32ad288579b8c8537220d96))
* **database:** add environments layer ([4c42e8b](https://github.com/sqlwarden/sqlwarden/commit/4c42e8b64ac1c6e240d559136911bcffc8fb65f7))
* **database:** add organizations layer, remove tenants ([aaea984](https://github.com/sqlwarden/sqlwarden/commit/aaea984fe1be7db580d8629b857a9b2fbfd04655))
* **database:** add roles and policy binding layers ([5e05f26](https://github.com/sqlwarden/sqlwarden/commit/5e05f2685c8dc9bcde45d7f394ae558e7e5f3211))
* **database:** migrate Account ID to int64 (BIGSERIAL) ([6bcf05c](https://github.com/sqlwarden/sqlwarden/commit/6bcf05c2bb70ed7f4f10dfb156620ac1e8166829))
* **database:** update teams to int64 IDs and new schema ([11e22fb](https://github.com/sqlwarden/sqlwarden/commit/11e22fb7fc1e993863af51174d1735dfa6565ed7))
* **database:** update workspaces and connections to new schema ([20f58af](https://github.com/sqlwarden/sqlwarden/commit/20f58af49650482b8d87295cb18f03d4af7ab7e4))
* **db:** add support for both sqlite and postgres ([#27](https://github.com/sqlwarden/sqlwarden/issues/27)) ([d4594d3](https://github.com/sqlwarden/sqlwarden/commit/d4594d31903246b207d55e471c93333001fc1c6f))
* **db:** change database layer to use pgx and sqlc for type-safe queries ([#23](https://github.com/sqlwarden/sqlwarden/issues/23)) ([edb6efc](https://github.com/sqlwarden/sqlwarden/commit/edb6efc16126f1d29956599d96261150a8d61910))
* **db:** migrate to pgx and sqlc for type-safe queries ([edb6efc](https://github.com/sqlwarden/sqlwarden/commit/edb6efc16126f1d29956599d96261150a8d61910))
* **docker:** add docker image support and container registry publish ([#25](https://github.com/sqlwarden/sqlwarden/issues/25)) ([077b1c1](https://github.com/sqlwarden/sqlwarden/commit/077b1c1a63cb99b359d06d9a12bbef6e5f7b2678))
* **driver:** add driver interface and registry ([095cf22](https://github.com/sqlwarden/sqlwarden/commit/095cf2261859813cd40e11823c6966deb2070208))
* **driver:** add postgres, mysql, sqlite target drivers ([bfbbf0c](https://github.com/sqlwarden/sqlwarden/commit/bfbbf0c1344eba076452d875b65cc4229d5a247e))
* **encrypt:** add AES-256-GCM encryption helpers ([85269f6](https://github.com/sqlwarden/sqlwarden/commit/85269f64127754e00530481a1c1b818cee9c288e))
* **encrypt:** add encryption key rotation for connection DSNs and files ([8ac27fc](https://github.com/sqlwarden/sqlwarden/commit/8ac27fc064258eb42c5e5c0748ef29e71e5e0531))
* **enforcer:** add comprehensive enforcer test and resource hierarchy implementation ([7a90522](https://github.com/sqlwarden/sqlwarden/commit/7a905223606c3e50320d3261675de7d522baa87d))
* **environments:** add workspace environment management ([1098814](https://github.com/sqlwarden/sqlwarden/commit/10988145450c775c78652c18c8531e8f6e58b8bb))
* **files:** add file storage service foundation ([96dd545](https://github.com/sqlwarden/sqlwarden/commit/96dd5458acdf886322e204418190aecbfd63c71e))
* **files:** add IDE file browser APIs ([6ed5b64](https://github.com/sqlwarden/sqlwarden/commit/6ed5b643820926df62e4f1142bf26550d1e38d71))
* **files:** add revision retention reaper ([49a690c](https://github.com/sqlwarden/sqlwarden/commit/49a690cb2c93a45852873efb3c9e744f455b6ad7))
* **files:** add workspace file storage foundation ([1465d77](https://github.com/sqlwarden/sqlwarden/commit/1465d7797d2af870162e06311b6c1cf6155a4e5d))
* **files:** track storage backend for content ([1bac8aa](https://github.com/sqlwarden/sqlwarden/commit/1bac8aa4fa19298a9b338eb4f1c1a1c84af8fdde))
* **frontend:** add minimal home landing page ([237404b](https://github.com/sqlwarden/sqlwarden/commit/237404b77d3383f1631e9eaecbb4f7a96875ec2c))
* **frontend:** add organization app shell ([7e5724b](https://github.com/sqlwarden/sqlwarden/commit/7e5724b2043fe1ae02f9e4283a6214e462afefc4))
* **frontend:** add organization selection experience ([03378f1](https://github.com/sqlwarden/sqlwarden/commit/03378f155cf76194518055d9aaafbfbc846d2fe4))
* **frontend:** add query and api groundwork ([0f930fd](https://github.com/sqlwarden/sqlwarden/commit/0f930fd451be8b97ad1ff97915a6e8cc1679232f))
* **frontend:** add settings sidebar and migrate icons to hugeicons ([5c43a4a](https://github.com/sqlwarden/sqlwarden/commit/5c43a4a26bd2c47af6654443fbf4e94b8ca496ef))
* **frontend:** add workspace navigation shell ([d1d458b](https://github.com/sqlwarden/sqlwarden/commit/d1d458bf212d73c06e653341f1174c7ca2cc5a57))
* gate workspace pages by effective permissions ([57a5489](https://github.com/sqlwarden/sqlwarden/commit/57a548989dcd542c7c97ef2f2ec8197b2082adbe))
* **ide:** add actions slot to SidebarPane header ([551c349](https://github.com/sqlwarden/sqlwarden/commit/551c349240ac5238f4d520e07c92dcc4839cc85f))
* **ide:** add codemirror 6 sql editor with custom css-var theme ([b971aa6](https://github.com/sqlwarden/sqlwarden/commit/b971aa6c8aa593513153e7e1f0e10141fafbdd67))
* **ide:** add collapsible database panel with environment/connection tree ([f04f840](https://github.com/sqlwarden/sqlwarden/commit/f04f840f6c8046c39fb57550ac622e952d90fd15))
* **ide:** add context menu, header buttons, and create dialog to FilesPanel ([6c2b9e1](https://github.com/sqlwarden/sqlwarden/commit/6c2b9e18599eaff4d230bcaffe81cd50ae9be515))
* **ide:** add CreateItemDialog for new file/folder ([60a2d92](https://github.com/sqlwarden/sqlwarden/commit/60a2d92f1a261e80a1f3b4d2d2111edff021c5e7))
* **ide:** add delete file/folder with confirmation dialog to context menu ([252a6ce](https://github.com/sqlwarden/sqlwarden/commit/252a6cedd20110581028ace57b391be663552dfb))
* **ide:** add etag/isDirty/fileId to EditorTab, add updateTabEtag action ([7de29a4](https://github.com/sqlwarden/sqlwarden/commit/7de29a4bd1855d435c5732df0455859151775d3a))
* **ide:** add foreground query cancellation ([21d6ac9](https://github.com/sqlwarden/sqlwarden/commit/21d6ac9ff6c8f79cc541c34f8937d565dce20754))
* **ide:** add ide tab bar with type icons and close button ([a0c9e1f](https://github.com/sqlwarden/sqlwarden/commit/a0c9e1fd521fca4592959f381d98430ef3f3043b))
* **ide:** add ide toolbar with connection selector and run button ([e358902](https://github.com/sqlwarden/sqlwarden/commit/e358902832b19231f63f159c609b542f612208cf))
* **ide:** add lazy-loading collapsible file tree panel ([cba9585](https://github.com/sqlwarden/sqlwarden/commit/cba9585def18ec371d73b90391ac4dfa61fdb9aa))
* **ide:** add private file content API functions ([2a903d9](https://github.com/sqlwarden/sqlwarden/commit/2a903d96a8fb9a03f3a46e587cf2b3a83c1f86e1))
* **ide:** add reusable SidebarPane wrapper ([12c2f4d](https://github.com/sqlwarden/sqlwarden/commit/12c2f4d80b9a1d8c60cd1bb98ed5e2aca75fae06))
* **ide:** add right-click FileContextMenu with cursor-position anchor ([c5d36e0](https://github.com/sqlwarden/sqlwarden/commit/c5d36e0f3ab26418de2409aab33099a9c415358c))
* **ide:** add save button and dirty indicator to tab bar ([2211cb6](https://github.com/sqlwarden/sqlwarden/commit/2211cb6d2ec5af9720c993a7c9026ec5da6bb31f))
* **ide:** add SaveAsDialog with name input and location picker ([15f5141](https://github.com/sqlwarden/sqlwarden/commit/15f51413844294647081b4b2ccfa1beb5538eb48))
* **ide:** add tabbed results area with Results/History/Explain panes ([84f37ed](https://github.com/sqlwarden/sqlwarden/commit/84f37edb22fbec562bd8ab076b58a7be973a6902))
* **ide:** add useFileContent hook for loading file tab content ([f2ffb01](https://github.com/sqlwarden/sqlwarden/commit/f2ffb01a8a3ae70eaebfae8e76b3cefeb9316a73))
* **ide:** add YDocRegistry with BroadcastChannel provider ([d06b084](https://github.com/sqlwarden/sqlwarden/commit/d06b084cadca9a04870d7e8843a2bbe738d4ac53))
* **ide:** add zustand ide store with indexeddb persistence ([af7cb23](https://github.com/sqlwarden/sqlwarden/commit/af7cb238b41823dfd24b2058bc18871aa756c39c))
* **ide:** allow closing all tabs to reach empty state with onboarding UI ([63fe7ee](https://github.com/sqlwarden/sqlwarden/commit/63fe7ee7618d54c9e6c86769940e403c1b405bc7))
* **ide:** assemble full ide layout with store, editor, sidebar, results ([87a8d2f](https://github.com/sqlwarden/sqlwarden/commit/87a8d2f34b7d75b39ef9fbec176e79a21f91f823))
* **ide:** card-style empty state with new console, new file, open file actions ([c4b86e8](https://github.com/sqlwarden/sqlwarden/commit/c4b86e8bce14382cd5349ae7526c736ab419d1cf))
* **ide:** connect/disconnect with real sessions, backend session sync on mount ([af9a30d](https://github.com/sqlwarden/sqlwarden/commit/af9a30d99695a072ec849dc41e65a491afaba554))
* **ide:** driver icons in tabs/toolbar, green dot, connection context menu, fix select widths ([9288274](https://github.com/sqlwarden/sqlwarden/commit/9288274d7166491f75f4a1bf7b746b757c9cc342))
* **ide:** editor status bar, tab/editor border, searchable connection selector, driver icon on console tabs ([0fcb17f](https://github.com/sqlwarden/sqlwarden/commit/0fcb17f04cc2d8edffa41d4cf6cca98a63c811ea))
* **ide:** explorer toggle in title bar, rename sidebar to Explorer, consistent accent color ([2f745da](https://github.com/sqlwarden/sqlwarden/commit/2f745dac419ae7b36b3069512056fceb3c6745b0))
* **ide:** file type selector, save to toolbar, close warning, fix dirty state on open ([df67608](https://github.com/sqlwarden/sqlwarden/commit/df67608b6767dbc5531764a3c9fa345f166d3360))
* **ide:** install codemirror, zustand, idb-keyval, geist-mono ([8d10784](https://github.com/sqlwarden/sqlwarden/commit/8d107843dd6dd9fbbda6da62413451ce3bffbf53))
* **ide:** move IDE to standalone /ide/$org_slug route with top-bar user menu ([8bc058a](https://github.com/sqlwarden/sqlwarden/commit/8bc058a43b3bd830fc74b71c9608b2713ef4f3a2))
* **ide:** new connection dialog with postgres/mysql driver registry ([42f9946](https://github.com/sqlwarden/sqlwarden/commit/42f99468ea9686f20e320b5eb4296bb7da51d69c))
* **ide:** new environment dialog in explorer, retain hover on file context menu ([a561db5](https://github.com/sqlwarden/sqlwarden/commit/a561db50eaf2f065863092ca2f9e51e3412b3bf2))
* **ide:** numbered consoles with Y.js sync, cross-window tab list, fix empty state on load ([9803446](https://github.com/sqlwarden/sqlwarden/commit/98034465e7a7a71a8b83becc1b62cfc8f7b39f29))
* **ide:** per-environment connection create button with env-scoped permission check ([5cfde9d](https://github.com/sqlwarden/sqlwarden/commit/5cfde9dc8559ce2e271cf357bc51130d340e0998))
* **ide:** per-mode editor theme selection with lazy-loaded CM6 theme packs ([ec96f0c](https://github.com/sqlwarden/sqlwarden/commit/ec96f0c7b121e2740c45783b43c7637db6cb9a01))
* **ide:** per-tab query running state, spinner on tab, warn on close ([a159e04](https://github.com/sqlwarden/sqlwarden/commit/a159e04508b4b9201c750f6770a0f597df77efbe))
* **ide:** read Y.Doc content in IdeToolbar for save operations ([dd230c7](https://github.com/sqlwarden/sqlwarden/commit/dd230c7bf9fdf511f06240a6a578f7664dae21fa))
* **ide:** redesign connection dialog with driver cards, per-driver forms, driver badges in explorer ([2e97bca](https://github.com/sqlwarden/sqlwarden/commit/2e97bca7593909797491757fa40fa81aab8a9700))
* **ide:** remove kbd hints from toolbar, sync session green dot across windows ([ff4a240](https://github.com/sqlwarden/sqlwarden/commit/ff4a240e93d3a14791d414861b50263c7f61c619))
* **ide:** resizable results table with sticky row numbers, cell detail panel, keyboard nav, drag select ([ce21e68](https://github.com/sqlwarden/sqlwarden/commit/ce21e68b0c2980a5f6966f479cea2603d9c69e97))
* **ide:** roboto mono font, sidebar trigger to footer, logo in collapsed sidebar, remove IDE logo ([64f67eb](https://github.com/sqlwarden/sqlwarden/commit/64f67eb9ff2aeb093945f5c88e7b300456a2815a))
* **ide:** run query under cursor instead of full tab content on shortcut ([e2079ad](https://github.com/sqlwarden/sqlwarden/commit/e2079ad977e2596f3968b3766160f22bcad21a76))
* **ide:** run selected SQL only via EditorView registry, fall back to full document ([490af2e](https://github.com/sqlwarden/sqlwarden/commit/490af2e54d0973d5d0034b066f388a1ccc4ee2d3))
* **ide:** show Save button for connection tabs, allow saving console content as file ([539f4cb](https://github.com/sqlwarden/sqlwarden/commit/539f4cb7c09401fbf3f771496d0041e257a261d0))
* **ide:** use real driver SVG icons, replace card grid with select for driver picker ([19e0ee3](https://github.com/sqlwarden/sqlwarden/commit/19e0ee3d00828063659bf7ca452062dd867c6146))
* **ide:** warn before closing a console with unsaved content ([510f018](https://github.com/sqlwarden/sqlwarden/commit/510f018c4787e038988bb3297ac6083e7f14116b))
* **ide:** wire file content loading, cmd+s save, and loading/error states ([c3927c1](https://github.com/sqlwarden/sqlwarden/commit/c3927c19776614b18b95149b3b15f652d313bd02))
* **ide:** wire Run button to query API, display results table in results pane ([a2ae87e](https://github.com/sqlwarden/sqlwarden/commit/a2ae87e73493b8ff78e9df871e9765913112347e))
* **ide:** wire Y.Doc through SqlEditor, useFileContent, and WorkspaceIde ([6b8b549](https://github.com/sqlwarden/sqlwarden/commit/6b8b5495c8e79bdc028a9e9503335c7ba7c75d70))
* **ide:** Y.js cross-window sync with BC protocol and etag/dirty state sync ([ae38fe3](https://github.com/sqlwarden/sqlwarden/commit/ae38fe3d45ad8f1004ac23a5f3647b2c7f41a5fb))
* implement role management for organization level roles and workspace level roles ([6c299d8](https://github.com/sqlwarden/sqlwarden/commit/6c299d82517762beaeae8d187ba66b7b7a2cd475))
* initial commit - project bootstrapped from autostrada.dev ([5cdddc9](https://github.com/sqlwarden/sqlwarden/commit/5cdddc9c52eb89a249704e1ac401b111acaec4e6))
* **instance:** add editable instance settings ([15e2c62](https://github.com/sqlwarden/sqlwarden/commit/15e2c629d088831faf52bbac419e6e57c37ae20d))
* **me:** implement /me personal spaces routes, handlers, middleware and tests ([829625c](https://github.com/sqlwarden/sqlwarden/commit/829625c633ad74b5a90fd63fc822b1c1b79d9616))
* **migrations:** add postgres RBAC schema overhaul migration ([f007855](https://github.com/sqlwarden/sqlwarden/commit/f007855ea6c6fde516c060b9cb0c76beac2cccb0))
* **migrations:** add schema migrations 000003-000007 (auth, teams, casbin, connections, roles) ([5db0a6e](https://github.com/sqlwarden/sqlwarden/commit/5db0a6e51116ae69d1b2c493074426e6f7669e45))
* **migrations:** add sqlite RBAC schema overhaul migration ([aeeebcd](https://github.com/sqlwarden/sqlwarden/commit/aeeebcdbda8aa693ce2d08e12e4d23310bf2494d))
* **migrations:** add unique partial index for personal space workspace names ([a7d114e](https://github.com/sqlwarden/sqlwarden/commit/a7d114e34d67ecfd7f1e767b32b7430552cac362))
* **org:** add organization settings page ([646ebb3](https://github.com/sqlwarden/sqlwarden/commit/646ebb32c34e78b1cb947d8fa32febfd97b294df))
* **org:** remove placeholder home page ([36afd8d](https://github.com/sqlwarden/sqlwarden/commit/36afd8d9783eee052d4ecf7dc25c8c831805e90e))
* **orgs:** add member candidate search ([315e9a3](https://github.com/sqlwarden/sqlwarden/commit/315e9a30d35394e62a99d8989c603ff64388b51c))
* **query:** return backend execution duration in ResultSet, use it in results pane ([7e6744b](https://github.com/sqlwarden/sqlwarden/commit/7e6744b5d77925c708214d328294ceb58cb09a87))
* **rbac:** add environment-scope to ListAccessibleConnections, add ListAccessibleEnvironments ([460b7de](https://github.com/sqlwarden/sqlwarden/commit/460b7deb8d8b7ae2f89b6d5e5c15c3fedbbeaa1e))
* **rbac:** add workspace membership principals ([2350de8](https://github.com/sqlwarden/sqlwarden/commit/2350de8ad19e2a8c9a26b6ded93768761bbba729))
* **rbac:** connection inherits environment-scope bindings via dual hierarchy rows ([95e85f8](https://github.com/sqlwarden/sqlwarden/commit/95e85f8abe92052ecaa825d8158bea89c2d3f5e8))
* **rbac:** introduce workspace level roles, expand enforcer and accessible resources test, implement list connections/workspace apis ([a8a0fef](https://github.com/sqlwarden/sqlwarden/commit/a8a0fefa3dfd2f5c1a4044b3b6041b5566c84883))
* **rbac:** propagate ancestor visibility for discovery ([48e4cdc](https://github.com/sqlwarden/sqlwarden/commit/48e4cdc4a643a0d79d4af387373c19d5544fbac2))
* **rbac:** source permission metadata from api ([8ac2df8](https://github.com/sqlwarden/sqlwarden/commit/8ac2df8c44b89b4301078167004054991db73d12))
* **rbac:** use friendly builtin role constants ([f3f29de](https://github.com/sqlwarden/sqlwarden/commit/f3f29de57911ae09215ee141effeb3254bcf1bc8))
* **result:** add normalized ResultSet type ([6d55bc7](https://github.com/sqlwarden/sqlwarden/commit/6d55bc730d3fd775521bb721756ead6aaca92ed1))
* **schema:** add database schema introspection abstraction, cache, and API ([4e4d432](https://github.com/sqlwarden/sqlwarden/commit/4e4d432d27612468fc4d51eecfb638a002304f8c))
* **server:** support config driven https ([09b5d5e](https://github.com/sqlwarden/sqlwarden/commit/09b5d5eff8f24b6e9ab23dc5b7c373f4f63fecee))
* **setup:** create first organization during bootstrap ([9a29e73](https://github.com/sqlwarden/sqlwarden/commit/9a29e73d86a668f2bf3ffbfa6c7480b2ded742a1))
* **token:** add JWT access token and refresh token helpers ([ab16ba4](https://github.com/sqlwarden/sqlwarden/commit/ab16ba4dabfc2e4f3b7022aacda7d83eeb6fd3b8))
* **ui:** abstract and reuse table headers, search icon, debounced query, and show prerender loading ([1328630](https://github.com/sqlwarden/sqlwarden/commit/1328630200bfdd8ebdc903d053f2e08f2053d281))
* **ui:** abstract icon system with runtime pack switching (HugeIcons, Lucide, Remix) ([d2d312d](https://github.com/sqlwarden/sqlwarden/commit/d2d312de30bae41ec93ee244c59292b5a811b866))
* **ui:** add administration and instance management ([244bd0a](https://github.com/sqlwarden/sqlwarden/commit/244bd0a33356794f49f656edfd1412fd8bc26604))
* **ui:** add auth shell foundation ([7cda6de](https://github.com/sqlwarden/sqlwarden/commit/7cda6dee65defa687dca015635cc3783b94cb838))
* **ui:** add react project ([#28](https://github.com/sqlwarden/sqlwarden/issues/28)) ([3aef5e8](https://github.com/sqlwarden/sqlwarden/commit/3aef5e8c28000d31402eb0c31f94658d0ed2d2e5))
* **ui:** add resizable app sidebar ([417ed95](https://github.com/sqlwarden/sqlwarden/commit/417ed952817fb351ea0cab823fc445467b46894d))
* **ui:** add support for changing editor font style and size ([3dd94d6](https://github.com/sqlwarden/sqlwarden/commit/3dd94d64610bd8474c597f14b98c897319f88043))
* **ui:** add workspace policies page ([e34b13a](https://github.com/sqlwarden/sqlwarden/commit/e34b13a9a02b16726320bdec912bb0861ad70abf))
* **ui:** change design layout in pages and remove unnecessary files ([fff8ca5](https://github.com/sqlwarden/sqlwarden/commit/fff8ca5af288b733f61d0c60e2018006c5610160))
* **ui:** change font ([880ffa9](https://github.com/sqlwarden/sqlwarden/commit/880ffa985a57f4fe42f961ac005f8f56d5e76142))
* **ui:** change shadcn button to show pointer on hover ([e7ae443](https://github.com/sqlwarden/sqlwarden/commit/e7ae443dddd7e2c1ee6c1304acdd0e33c0ffb290))
* **ui:** change ui design system ([a8e6839](https://github.com/sqlwarden/sqlwarden/commit/a8e6839d55e489416e1a2f90444a6cd12a449e26))
* **ui:** change ui design system ([f24bddd](https://github.com/sqlwarden/sqlwarden/commit/f24bddde91780578f4165f6dd18bc5248779cba1))
* **ui:** consolidate access control into tabbed Members/Policies sections with consistent entity design ([6e6c633](https://github.com/sqlwarden/sqlwarden/commit/6e6c633ce88c3b7fd1d406a17370f6a16b5d975b))
* **ui:** hide menu items based on permissions, show toast on top center ([d5f2b8b](https://github.com/sqlwarden/sqlwarden/commit/d5f2b8b95cebe5219ca452fe9bd062272bcbaf88))
* **ui:** implement policies page for org level policies and workspace level policies ([e9101f4](https://github.com/sqlwarden/sqlwarden/commit/e9101f478d4725d0d61fc5bf7daf3cd5fabb73b1))
* **ui:** new preset test from shadcn ([ac3f1c6](https://github.com/sqlwarden/sqlwarden/commit/ac3f1c64a7ab77b01ce6c0805323e6a3b6f87f78))
* **users:** add instance user management ([96f7166](https://github.com/sqlwarden/sqlwarden/commit/96f71660b999be72899d8ef0b1a093b7a33fb081))
* **web:** seed local org for single-user mode ([c4aa9aa](https://github.com/sqlwarden/sqlwarden/commit/c4aa9aad945b5784aa61701a46f37fb5585ec6f7))
* **workspaces:** add effective member listing ([036a871](https://github.com/sqlwarden/sqlwarden/commit/036a871d4e1c73c7fae6a0ea52054fd13896f4ec))


### Bug Fixes

* **api:** align single resource reads with access lists ([d8bf1bc](https://github.com/sqlwarden/sqlwarden/commit/d8bf1bc7f81eca76ee318211b79559a223d8f3c8))
* **api:** bind query sessions to connection ([3cdb376](https://github.com/sqlwarden/sqlwarden/commit/3cdb376306809dd4e6bf9229537c90b8a9156669))
* **api:** block account registration until instance setup is complete ([c9ce40e](https://github.com/sqlwarden/sqlwarden/commit/c9ce40e54632431739d5715c6931500117a1f860))
* **api:** classify domain errors in handlers ([7aa9d64](https://github.com/sqlwarden/sqlwarden/commit/7aa9d64a461a77f80429474cd1d8426323f39735))
* **api:** enforce resource mutability rules ([d0ab9db](https://github.com/sqlwarden/sqlwarden/commit/d0ab9db70f6c38d0a40222895f7463f79c5c2fec))
* **api:** harden connection runtime access ([d93dd76](https://github.com/sqlwarden/sqlwarden/commit/d93dd769cf443ce43aea42e58173c62cba29a152))
* **api:** make errors json consistent with lowercase typing ([f7da30c](https://github.com/sqlwarden/sqlwarden/commit/f7da30cc9c3f402c1962d2e3d67dff7e54925b99))
* **api:** normalize ui-facing error contracts ([0b0a963](https://github.com/sqlwarden/sqlwarden/commit/0b0a9633291ba5d36fa69a299c22513f46d70222))
* **api:** require org membership for team joins ([45b3f86](https://github.com/sqlwarden/sqlwarden/commit/45b3f867fbc5b6060cbbfbc3bfcc7101184979f9))
* **api:** require policy read for workspace policies ([07df3dd](https://github.com/sqlwarden/sqlwarden/commit/07df3dd1041d7cb8c8daeb36f3bcf0f9f294727b))
* **api:** return 422 on duplicate org name instead of 500 ([b60954d](https://github.com/sqlwarden/sqlwarden/commit/b60954dfbf3f80740c4bae36fb2cf41d3361e3cd))
* **api:** satisfy audit checks ([17bf186](https://github.com/sqlwarden/sqlwarden/commit/17bf186222e1cacdf5e7f704a425c6191097f22b))
* **api:** standardize validation error messages ([f10907d](https://github.com/sqlwarden/sqlwarden/commit/f10907ddb52a52304c6658ef562f098cabe07a49))
* **auth:** clear user scoped query cache ([b0cafbb](https://github.com/sqlwarden/sqlwarden/commit/b0cafbba716722a4e759ae3e639e5878fa27dba4))
* **authz:** block deleting roles with active bindings ([a704671](https://github.com/sqlwarden/sqlwarden/commit/a704671b465bca900a03baf8dba3134c3ff3e72d))
* **ci:** allow upto 250 sized commit headers ([9c9354c](https://github.com/sqlwarden/sqlwarden/commit/9c9354c7fa8ae385d62b7c1e09669068d6acd3a5))
* **ci:** use correct output variable and add tag check ([#5](https://github.com/sqlwarden/sqlwarden/issues/5)) ([63acff9](https://github.com/sqlwarden/sqlwarden/commit/63acff9a2f92333cdb7b25373c1c292e2ee8d47b))
* **connection:** remove unused newMockOpen helper ([a75ba3d](https://github.com/sqlwarden/sqlwarden/commit/a75ba3d2bab0f7d28e06eb05133f472e0e284c21))
* **db:** fix hardcoded owner_type in InsertEnvironment and InsertConnection hierarchy rows ([c23f56d](https://github.com/sqlwarden/sqlwarden/commit/c23f56dc07a69d4555ffc55d5392b9d5cc7bd569))
* **deps:** pin tanstack router family to compatible latest versions ([c108867](https://github.com/sqlwarden/sqlwarden/commit/c1088670affd00f132a9187bf5b4a9aa73f20a0c))
* **driver:** fix go.sum for pgx/puddle, use strings.SplitSeq in mysql DSN parser ([c0a7aa0](https://github.com/sqlwarden/sqlwarden/commit/c0a7aa0ef644c4165d32aa50a3479ca8ebec8fdb))
* **frontend:** mark organization visit link as non-native button ([1c5f473](https://github.com/sqlwarden/sqlwarden/commit/1c5f473a5379071926b3781f13fd2e955336ac13))
* **frontend:** resolve tsc --noEmit type errors ([8bdadec](https://github.com/sqlwarden/sqlwarden/commit/8bdadec68e5e4bcdd4a3a5c155b6dbbfbff332e4))
* **hooks:** prevent panic in debugQueryLoggerHook when query result is nil ([d1daa6f](https://github.com/sqlwarden/sqlwarden/commit/d1daa6fd0043fbc56b0b4c975e038750d285f192))
* **ide:** compute console number from existing tabs instead of persistent counter ([1080b59](https://github.com/sqlwarden/sqlwarden/commit/1080b59cb406abb5aa16c961d5fac039cb17dd85))
* **ide:** cursor after semicolon or in blank line now runs preceding statement ([c720f21](https://github.com/sqlwarden/sqlwarden/commit/c720f21aa6c5c8de987f854b8e833a9b84f0cbd5))
* **ide:** handle null rows/columns in ResultSet for DML queries ([823c983](https://github.com/sqlwarden/sqlwarden/commit/823c983ee9966ce45918f1d67a7a9cff2ef00e14))
* **ide:** nativeButton=false on span triggers, replace onCollapse/onExpand with onResize ([9718199](https://github.com/sqlwarden/sqlwarden/commit/9718199d3581c26c41e0875ed53ab661ccb5c21a))
* **ide:** per-workspace tab isolation, Y.Doc lifecycle, and reload persistence ([bd5531a](https://github.com/sqlwarden/sqlwarden/commit/bd5531ad10ab278f0027490a2df07ae77b9d3076))
* **ide:** populate Y.Doc before SqlEditor mounts, always load file content on refresh ([44d15a9](https://github.com/sqlwarden/sqlwarden/commit/44d15a97dced750a49d08674fedd1260a201fe24))
* **ide:** preserve active tab on cross-window open/reload, fix spurious dirty flag on peer sync ([e49719e](https://github.com/sqlwarden/sqlwarden/commit/e49719e80ec203f118000d9889cf0859dcef1cce))
* **ide:** preserve unsaved indicator on tab switch, fix scroll reset on cell click ([8a48346](https://github.com/sqlwarden/sqlwarden/commit/8a483460b4ea1ae8b3eed2bb9bea15c803538e2f))
* **ide:** prevent newline on Mod-Enter by consuming key in CodeMirror keymap ([324ed70](https://github.com/sqlwarden/sqlwarden/commit/324ed7034b79ba5ab56ea0ec10bcea14cc529722))
* **ide:** prevent redundant file content fetches on tab switch ([aa98549](https://github.com/sqlwarden/sqlwarden/commit/aa9854988536f7ece0e5b8062961a7a5b431d325))
* **ide:** remove mismatched @codemirror/view keymap import, use window capture instead ([84125db](https://github.com/sqlwarden/sqlwarden/commit/84125dba5a83c01cfbd517b798598b7d6b1d838e))
* **ide:** remove monospace from connection placeholder, add collapsible sidebar toggle ([bebf5a8](https://github.com/sqlwarden/sqlwarden/commit/bebf5a82d59f8fcbd6312ac26a757962a8be2d40))
* **ide:** scope IndexedDB state per account to prevent cross-user data leakage ([669431e](https://github.com/sqlwarden/sqlwarden/commit/669431e1a63c6e8d348a10ea323067026d982835))
* **ide:** scope Y.js and store BroadcastChannels per account to prevent cross-user content sync ([88cad5a](https://github.com/sqlwarden/sqlwarden/commit/88cad5a16e14cc26502d8ecddd7b33d6462582d8))
* **ide:** sidebar toggle in toolbar, plain resize handle, workspace name in db pane ([1fd5359](https://github.com/sqlwarden/sqlwarden/commit/1fd53595aa22b39d84365342ffafa2a81d832a14))
* **ide:** swap run/connection layout, connection empty states, handle-click sidebar toggle ([f19515d](https://github.com/sqlwarden/sqlwarden/commit/f19515d7b134203a76e6d8b3779478b9c5e2b1e4))
* **ide:** use percentage strings for panel sizes (numbers were treated as px) ([406b344](https://github.com/sqlwarden/sqlwarden/commit/406b3447093a4aee6c235f445c7504c9785f4e57))
* **ide:** write empty content on file creation so first open returns 200 ([9c5a595](https://github.com/sqlwarden/sqlwarden/commit/9c5a5955a1a9960f44c383189ec914018bb5cdb9))
* **lint:** replace HasPrefix+TrimPrefix with CutPrefix in handlers_workspaces ([0014761](https://github.com/sqlwarden/sqlwarden/commit/0014761b8c5cf1bdeba3428da9af38266cacc03e))
* **org:** display organization name in sidebar header ([5c9c26c](https://github.com/sqlwarden/sqlwarden/commit/5c9c26c4390ca9209d61cc72054365c677041a74))
* **rbac:** prevent deleting last org owner policy ([6bf6762](https://github.com/sqlwarden/sqlwarden/commit/6bf67622bc3b36fd4ece598c6be9f98f340453f8))
* **rbac:** require org read for team directory ([26af453](https://github.com/sqlwarden/sqlwarden/commit/26af45336b2c5a84d586252c826bc31677b480e6))
* **rbac:** scope discovery by binding level ([33fa855](https://github.com/sqlwarden/sqlwarden/commit/33fa8557a4df41ce1ffc20fbbfe63f7febb42f34))
* **rbac:** separate effective resource permissions ([54f1493](https://github.com/sqlwarden/sqlwarden/commit/54f149320657a7b735aa4a970d8003fdef01b0bd))
* **result:** remove stale loop var copy, use any alias ([78e987a](https://github.com/sqlwarden/sqlwarden/commit/78e987a05ac73407c307b954c52c362702a98cf1))
* **roles:** show binding count on delete conflict, fix confirmation dialog copy ([79f3043](https://github.com/sqlwarden/sqlwarden/commit/79f304397de11dd625732243ac3a12abeb578307))
* **security:** gate sqlite target file connections ([4677ba6](https://github.com/sqlwarden/sqlwarden/commit/4677ba6a748ff6f7ba9a77191884b26b5cfb5581))
* **security:** protect owner-level org policy grants ([1710a5d](https://github.com/sqlwarden/sqlwarden/commit/1710a5d2263241ef8b8416df4e037d3216dfb04e))
* **style:** reformat with gofmt ([c546457](https://github.com/sqlwarden/sqlwarden/commit/c54645735c036e7a6ceb78a2630a0765031199a6))
* **tests:** use testcontainers singleton and bounded pools to fix connection exhaustion ([faaa1f9](https://github.com/sqlwarden/sqlwarden/commit/faaa1f92bddcad11b589a5950d855bcf65f7e553))
* **ui:** add overflow scrolling to dialogs, alert dialogs, popovers, and sheets ([d1c3883](https://github.com/sqlwarden/sqlwarden/commit/d1c3883878df1a1026f3e4834d78659cccd56876))
* **ui:** remove unnecessary pages ([59959f8](https://github.com/sqlwarden/sqlwarden/commit/59959f84e946d35327b5433060ee85f7a2f7d5ec))
* **ui:** show mobile sidebar trigger ([e53bc8d](https://github.com/sqlwarden/sqlwarden/commit/e53bc8dae103ba4b0d6a7b6515d0865be4c953d7))


### Performance Improvements

* **api:** use targeted access checks for single reads ([ba6d324](https://github.com/sqlwarden/sqlwarden/commit/ba6d324a06d4ba56f3927a280c291da032de7195))
* **frontend:** shrink bundle via icon subsetting, dev-only devtools, and font pruning ([f9370fc](https://github.com/sqlwarden/sqlwarden/commit/f9370fcf9aa998471d3a58541938fbe1e67c1571))


### Documentation

* add CLAUDE.md file ([bff2652](https://github.com/sqlwarden/sqlwarden/commit/bff2652cb246d4df4a9359fc38337f53550996a4))
* add rbac plans ([f5c8c14](https://github.com/sqlwarden/sqlwarden/commit/f5c8c14d0cac763bf89928ce970061a72e80e4d9))
* **api:** align contracts with strict hierarchy ([332df1f](https://github.com/sqlwarden/sqlwarden/commit/332df1fc2fc4b5d4ec82ecae42c196e0e27e7b84))
* **api:** finalize ui readiness contract ([740ea9d](https://github.com/sqlwarden/sqlwarden/commit/740ea9dd967ab3bdabceda6cd942d6cca67d0d8c))
* **architecture:** consolidate repository context ([900dcbc](https://github.com/sqlwarden/sqlwarden/commit/900dcbc8940ee2e90dff6982f6e6d1a5d454e6f7))
* **architecture:** refresh current implementation context ([913661d](https://github.com/sqlwarden/sqlwarden/commit/913661de6f38abea6f90f907507c54cad7ce61b2))
* archive stale implementation notes ([24dca20](https://github.com/sqlwarden/sqlwarden/commit/24dca203d47635961f32ed1ab8c4da3d1b538bd9))
* clarify org member and desktop access model ([cf7987b](https://github.com/sqlwarden/sqlwarden/commit/cf7987baf7cc087a3946eaa4384780650c0549b0))
* note pagination layering guidance ([c915f81](https://github.com/sqlwarden/sqlwarden/commit/c915f8101e75ce71a9fbaa8f347f636adfc8e5ed))
* remove reference rbac plan spec ([483ee22](https://github.com/sqlwarden/sqlwarden/commit/483ee227a92a512da18e1013f4bc37cf01c3e67d))
* update CLAUDE.md ([d22a6d0](https://github.com/sqlwarden/sqlwarden/commit/d22a6d0f1e28be37eb8a428d71e9eda28cc8f9d1))


### Code Refactoring

* **api:** drop legacy policy permission fields ([7e13879](https://github.com/sqlwarden/sqlwarden/commit/7e13879da13b9bcf987e01c92239d40b0d90047d))
* **api:** enforce strict environment connection hierarchy ([b1d864d](https://github.com/sqlwarden/sqlwarden/commit/b1d864d562cc2a3635494939a1f06ddcfee454a4))
* **api:** migrate config loading to viper ([a4bdb81](https://github.com/sqlwarden/sqlwarden/commit/a4bdb81f6fd64ac333823d948d30b09b9956d4b1))
* **api:** move paginated envelope to response ([421b021](https://github.com/sqlwarden/sqlwarden/commit/421b02116c2c5057805f1a49836ee3fb6a659484))
* **api:** move web app into internal package ([13eff89](https://github.com/sqlwarden/sqlwarden/commit/13eff8993177e47c464b514e83281f621b4c807f))
* **api:** normalize child resource ownership ([3750313](https://github.com/sqlwarden/sqlwarden/commit/3750313ddab82aaf232d09a149b82788b18c713f))
* **authz:** use explicit resource permission middleware ([77a749c](https://github.com/sqlwarden/sqlwarden/commit/77a749cafa331d33e4cb9b041968891c9ba19fae))
* **ci:** auto trigger goreleaser on release-please tag generation ([#19](https://github.com/sqlwarden/sqlwarden/issues/19)) ([1a76d4b](https://github.com/sqlwarden/sqlwarden/commit/1a76d4bf73ef9cb97e500b8a12cc4c823c097997))
* **ci:** consolidate goreleaser into release-please workflow ([#3](https://github.com/sqlwarden/sqlwarden/issues/3)) ([9016601](https://github.com/sqlwarden/sqlwarden/commit/9016601966a3f6cc2df6597a3b5c7258c2cb9b17))
* **ci:** standalone goreleaser workflow and change artifact name ([#7](https://github.com/sqlwarden/sqlwarden/issues/7)) ([ed9f314](https://github.com/sqlwarden/sqlwarden/commit/ed9f314c399fc71dc0655b7eb98f4942a78be845))
* **ci:** update workflow names for clarity and consistency ([#10](https://github.com/sqlwarden/sqlwarden/issues/10)) ([6db5f60](https://github.com/sqlwarden/sqlwarden/commit/6db5f60acd5c04577f573e6b62375a8ddb4aaaa1))
* **ci:** use github PAT token so goreleaser workflow is auto triggered ([1a76d4b](https://github.com/sqlwarden/sqlwarden/commit/1a76d4bf73ef9cb97e500b8a12cc4c823c097997))
* **db:** database methods to accept context.Context ([d395cc3](https://github.com/sqlwarden/sqlwarden/commit/d395cc3c1d044dc37965be46992703b5bafc4b10))
* **db:** drop unused binding list methods ([8290ac1](https://github.com/sqlwarden/sqlwarden/commit/8290ac15b327c7391e9d024193322ceba06a143b))
* **db:** inline simple paged list queries ([edfda97](https://github.com/sqlwarden/sqlwarden/commit/edfda979f922611727230b7aac4bb1c416eaac8f))
* **db:** remove redundant list methods ([a674cbd](https://github.com/sqlwarden/sqlwarden/commit/a674cbd240c1950eb3322dba8d9c7d408b0b6b17))
* **db:** unify workspace owner list path ([ffd9c80](https://github.com/sqlwarden/sqlwarden/commit/ffd9c803d7e779f602a9640701e99dda4d521a0d))
* **frontend:** adopt shadcn settings sidebar ([c27fcc9](https://github.com/sqlwarden/sqlwarden/commit/c27fcc937cc26e6b46f3a528202f46326ff0fef9))
* **frontend:** consolidate account and admin settings ([269c3d3](https://github.com/sqlwarden/sqlwarden/commit/269c3d326182b36493f146f283de6cca70cb9680))
* **frontend:** update settings app shell ([4582e26](https://github.com/sqlwarden/sqlwarden/commit/4582e26b213df57b4be12e8a4efb92da6114d335))
* **rbac:** make discovery permission-aware ([8e3ad19](https://github.com/sqlwarden/sqlwarden/commit/8e3ad19d13a18e471ac5f61eaa8ee4f266b72174))
* **rbac:** remove direct permission bindings ([b5d7737](https://github.com/sqlwarden/sqlwarden/commit/b5d773795a4441a8d9bba852c49a5aa5d6f2347b))
* **rbac:** simplify connection permissions ([f61baba](https://github.com/sqlwarden/sqlwarden/commit/f61baba13e6ee9bb2ea18337604743c08f0486f5))
* **rbac:** simplify organization builtin role names ([1187b96](https://github.com/sqlwarden/sqlwarden/commit/1187b96812cbcece2bf6002ba25e12b991f63b07))

## [0.5.0](https://github.com/sqlwarden/sqlwarden/compare/v0.4.0...v0.5.0) (2026-03-29)


### Features

* **db:** add support for both sqlite and postgres ([#27](https://github.com/sqlwarden/sqlwarden/issues/27)) ([62c127a](https://github.com/sqlwarden/sqlwarden/commit/62c127ab8482aa90f4c9e8e0a2e096636f85b209))
* **docker:** add docker image support and container registry publish ([#25](https://github.com/sqlwarden/sqlwarden/issues/25)) ([db477d0](https://github.com/sqlwarden/sqlwarden/commit/db477d04a20c3e25a39432b6f35766cd6ae388ee))
* **ui:** add react project ([#28](https://github.com/sqlwarden/sqlwarden/issues/28)) ([ed86d65](https://github.com/sqlwarden/sqlwarden/commit/ed86d6580f35c7ee3a2c0191dcd01b6ce5964801))

## [0.4.0](https://github.com/sqlwarden/sqlwarden/compare/v0.3.0...v0.4.0) (2026-02-22)


### Features

* **db:** change database layer to use pgx and sqlc for type-safe queries ([#23](https://github.com/sqlwarden/sqlwarden/issues/23)) ([1548947](https://github.com/sqlwarden/sqlwarden/commit/1548947d6cb09bcaabc9d2c40bb3d961d33bdfaf))
* **db:** migrate to pgx and sqlc for type-safe queries ([1548947](https://github.com/sqlwarden/sqlwarden/commit/1548947d6cb09bcaabc9d2c40bb3d961d33bdfaf))

## [0.3.0](https://github.com/sqlwarden/sqlwarden/compare/v0.2.5...v0.3.0) (2026-02-22)


### Features

* initial commit - project bootstrapped from autostrada.dev ([7d3ec4e](https://github.com/sqlwarden/sqlwarden/commit/7d3ec4e05361c693a1c7cfd0a99fc6d0895375a8))


### Bug Fixes

* **ci:** update name_template to not use capitalized OS names ([0133919](https://github.com/sqlwarden/sqlwarden/commit/0133919315ad288cf15de3d31a4485fcb1db1e1a))
* **ci:** use correct output variable and add tag check ([8c9dc74](https://github.com/sqlwarden/sqlwarden/commit/8c9dc749a42db420f6d1ea52fa0d698fea4b9293))
* **ci:** use correct output variable and add tag check ([#5](https://github.com/sqlwarden/sqlwarden/issues/5)) ([dec890f](https://github.com/sqlwarden/sqlwarden/commit/dec890f0e25c6e120489658aaa39695f47e745aa))


### Code Refactoring

* **ci:** auto trigger goreleaser on release-please tag generation ([#19](https://github.com/sqlwarden/sqlwarden/issues/19)) ([341ba62](https://github.com/sqlwarden/sqlwarden/commit/341ba6270699eec470cbb7011be17e0f2995753f))
* **ci:** consolidate goreleaser into release-please workflow ([4123c0a](https://github.com/sqlwarden/sqlwarden/commit/4123c0a5b9d7c3037f0396e844647ec573b1430b))
* **ci:** consolidate goreleaser into release-please workflow ([#3](https://github.com/sqlwarden/sqlwarden/issues/3)) ([7ee8ad2](https://github.com/sqlwarden/sqlwarden/commit/7ee8ad26acc1e84400cd72523e3373641722955f))
* **ci:** standalone goreleaser workflow and change artifact name ([#7](https://github.com/sqlwarden/sqlwarden/issues/7)) ([21e605b](https://github.com/sqlwarden/sqlwarden/commit/21e605b9195a7cfd9ff17812500f07e2da8a261e))
* **ci:** update workflow names for clarity and consistency ([d2075b0](https://github.com/sqlwarden/sqlwarden/commit/d2075b0d93eccd7b0793da9e0fe332078c77a161))
* **ci:** update workflow names for clarity and consistency ([#10](https://github.com/sqlwarden/sqlwarden/issues/10)) ([b5a250b](https://github.com/sqlwarden/sqlwarden/commit/b5a250b2aa702dcd8ee31f66b9279b19a6f5e0eb))
* **ci:** use github PAT token so goreleaser workflow is auto triggered ([341ba62](https://github.com/sqlwarden/sqlwarden/commit/341ba6270699eec470cbb7011be17e0f2995753f))

## [0.2.5](https://github.com/sqlwarden/sqlwarden/compare/v0.2.4...v0.2.5) (2026-02-22)


### Code Refactoring

* **ci:** auto trigger goreleaser on release-please tag generation ([#19](https://github.com/sqlwarden/sqlwarden/issues/19)) ([341ba62](https://github.com/sqlwarden/sqlwarden/commit/341ba6270699eec470cbb7011be17e0f2995753f))
* **ci:** use github PAT token so goreleaser workflow is auto triggered ([341ba62](https://github.com/sqlwarden/sqlwarden/commit/341ba6270699eec470cbb7011be17e0f2995753f))

## [0.2.4](https://github.com/sqlwarden/sqlwarden/compare/v0.2.3...v0.2.4) (2026-02-04)


### Code Refactoring

* **ci:** update workflow names for clarity and consistency ([d2075b0](https://github.com/sqlwarden/sqlwarden/commit/d2075b0d93eccd7b0793da9e0fe332078c77a161))
* **ci:** update workflow names for clarity and consistency ([#10](https://github.com/sqlwarden/sqlwarden/issues/10)) ([b5a250b](https://github.com/sqlwarden/sqlwarden/commit/b5a250b2aa702dcd8ee31f66b9279b19a6f5e0eb))

## [0.2.3](https://github.com/sqlwarden/sqlwarden/compare/v0.2.2...v0.2.3) (2026-02-04)


### Bug Fixes

* **ci:** update name_template to not use capitalized OS names ([0133919](https://github.com/sqlwarden/sqlwarden/commit/0133919315ad288cf15de3d31a4485fcb1db1e1a))


### Code Refactoring

* **ci:** standalone goreleaser workflow and change artifact name ([#7](https://github.com/sqlwarden/sqlwarden/issues/7)) ([21e605b](https://github.com/sqlwarden/sqlwarden/commit/21e605b9195a7cfd9ff17812500f07e2da8a261e))

## [0.2.2](https://github.com/sqlwarden/sqlwarden/compare/v0.2.1...v0.2.2) (2026-02-04)


### Bug Fixes

* **ci:** use correct output variable and add tag check ([8c9dc74](https://github.com/sqlwarden/sqlwarden/commit/8c9dc749a42db420f6d1ea52fa0d698fea4b9293))
* **ci:** use correct output variable and add tag check ([#5](https://github.com/sqlwarden/sqlwarden/issues/5)) ([dec890f](https://github.com/sqlwarden/sqlwarden/commit/dec890f0e25c6e120489658aaa39695f47e745aa))

## [0.2.1](https://github.com/sqlwarden/sqlwarden/compare/v0.2.0...v0.2.1) (2026-02-04)


### Code Refactoring

* **ci:** consolidate goreleaser into release-please workflow ([4123c0a](https://github.com/sqlwarden/sqlwarden/commit/4123c0a5b9d7c3037f0396e844647ec573b1430b))
* **ci:** consolidate goreleaser into release-please workflow ([#3](https://github.com/sqlwarden/sqlwarden/issues/3)) ([7ee8ad2](https://github.com/sqlwarden/sqlwarden/commit/7ee8ad26acc1e84400cd72523e3373641722955f))

## [0.2.0](https://github.com/sqlwarden/sqlwarden/compare/v0.1.0...v0.2.0) (2026-02-04)


### Features

* initial commit - project bootstrapped from autostrada.dev ([7d3ec4e](https://github.com/sqlwarden/sqlwarden/commit/7d3ec4e05361c693a1c7cfd0a99fc6d0895375a8))

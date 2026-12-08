package crashdash

import (
	"crypto/rand"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// ---- crypto / TOTP / passwords -------------------------------------------------

func TestTOTPRFC6238Vector(t *testing.T) {
	secret := Base32Encode([]byte("12345678901234567890"))
	// RFC 6238 SHA-1 at T=59s is 94287082 (8 digits); our 6-digit code is the last 6.
	eq(t, TOTPAt(secret, 59/30), "287082", "code")
	raw, err := base32Decode(secret)
	eq(t, err, nil, "decode err")
	eq(t, string(raw), "12345678901234567890", "decode")
	if _, ok := VerifyTOTP(secret, "000000", time.Unix(59, 0)); ok {
		t.Fatal("wrong code accepted")
	}
	step, ok := VerifyTOTP(secret, "287082", time.Unix(59, 0))
	eq(t, ok, true, "right code")
	eq(t, step, int64(1), "step")
}

func TestEncryptRoundTrip(t *testing.T) {
	key, other := make([]byte, 32), make([]byte, 32)
	rand.Read(key)
	rand.Read(other)
	blob, err := Encrypt("JBSWY3DPEHPK3PXP", key)
	eq(t, err, nil, "encrypt")
	if strings.Contains(blob, "JBSWY3DPEHPK3PXP") || !strings.HasPrefix(blob, "v1.") {
		t.Fatalf("bad blob %q", blob)
	}
	plain, err := Decrypt(blob, key)
	eq(t, err, nil, "decrypt")
	eq(t, plain, "JBSWY3DPEHPK3PXP", "plain")
	if _, err := Decrypt(blob, other); err == nil {
		t.Fatal("decrypt with the wrong key must fail")
	}
}

func TestPasswordHash(t *testing.T) {
	h := HashPassword("hunter2hunter2")
	if !strings.HasPrefix(h, "$argon2id$v=19$m=65536,t=3,p=1$") {
		t.Fatalf("unexpected hash format %q", h)
	}
	eq(t, VerifyPassword(h, "hunter2hunter2"), true, "right password")
	eq(t, VerifyPassword(h, "hunter2hunter3"), false, "wrong password")
	// A hash made by node-argon2 (the old Node.js version) must still verify, so existing logins keep working.
	node := "$argon2id$v=19$m=65536,t=3,p=1$kjKSxcEmnQtHfAFjUsOkpQ$SgxvcvCJdQ5kP6gHavYiuyxmQURxspuBMffh0ZlGYM8"
	eq(t, VerifyPassword(node, "correct horse battery staple"), true, "node-argon2 hash")
	eq(t, VerifyPassword(node, "correct horse battery stapl"), false, "node-argon2 hash, wrong password")
}

func TestVersions(t *testing.T) {
	eq(t, ValidTag("v1.0.12"), true, "valid")
	for _, bad := range []string{"1.0.12", "v1.0", "v1.0.1;rm", "latest", ""} {
		eq(t, ValidTag(bad), false, bad)
	}
	eq(t, NewerVersion("v1.0.10", "v1.0.9"), true, "10 > 9")
	eq(t, NewerVersion("v1.1.0", "v1.0.99"), true, "minor")
	eq(t, NewerVersion("v1.0.9", "v1.0.9"), false, "equal")
	eq(t, NewerVersion("v1.0.8", "v1.0.9"), false, "older")
	eq(t, NewerVersion("v9.9.9", "dev"), false, "dev builds never nag")
}

// ---- grouping ---------------------------------------------------------------

const pkg = "com.example.app"

func trace(line int, extra string) string {
	return "java.lang.IllegalStateException: boom " + extra + "\n" +
		"\tat " + pkg + ".data.Repo.load(Repo.kt:" + itoa(line) + ")\n" +
		"\tat " + pkg + ".ui.Main.onCreate(Main.kt:" + itoa(line+7) + ")\n" +
		"\tat android.app.Activity.performCreate(Activity.java:8595)"
}

func itoa(n int) string   { return strconv.Itoa(n) }
func fmtInt(n int) string { return strconv.Itoa(n) }

func TestFingerprintIgnoresLinesAndMessages(t *testing.T) {
	a := ComputeFingerprint(trace(10, "id=1"), pkg)
	b := ComputeFingerprint(trace(99, "id=2"), pkg)
	eq(t, a.Hash, b.Hash, "hash")
	eq(t, a.ExceptionClass, "java.lang.IllegalStateException", "class")
	eq(t, a.Title, "java.lang.IllegalStateException: boom id=1", "title")
}

func TestFingerprintDiffers(t *testing.T) {
	base := ComputeFingerprint(trace(10, ""), pkg).Hash
	if ComputeFingerprint(strings.Replace(trace(10, ""), "IllegalStateException", "IllegalArgumentException", 1), pkg).Hash == base {
		t.Fatal("different exception class must differ")
	}
	if ComputeFingerprint(strings.Replace(trace(10, ""), "Repo.load", "Repo.save", 1), pkg).Hash == base {
		t.Fatal("different app frame must differ")
	}
}

func TestFrameworkFramesBelowAppIgnored(t *testing.T) {
	a := ComputeFingerprint(trace(10, ""), pkg).Hash
	b := ComputeFingerprint(strings.NewReplacer("Activity.java:8595", "Activity.java:9000", "performCreate", "performCreate2").Replace(trace(10, "")), pkg).Hash
	eq(t, a, b, "hash")
}

func TestRootCauseUsed(t *testing.T) {
	tr := "java.lang.RuntimeException: Unable to start activity ComponentInfo{x/y}: java.lang.NullPointerException\n" +
		"\tat android.app.ActivityThread.performLaunchActivity(ActivityThread.java:3)\n" +
		"Caused by: java.lang.NullPointerException: name was null\n" +
		"\tat " + pkg + ".ui.Main.render(Main.kt:42)\n\t... 5 more"
	eq(t, len(ParseStackTrace(tr)), 2, "sections")
	fp := ComputeFingerprint(tr, pkg)
	eq(t, fp.ExceptionClass, "java.lang.NullPointerException", "class")
	eq(t, fp.Title, "java.lang.NullPointerException: name was null", "title")
}

func TestSyntheticLambdaNormalized(t *testing.T) {
	a := ComputeFingerprint("java.lang.Error: x\n\tat "+pkg+".A$$ExternalSyntheticLambda3.run(Unknown Source:2)", pkg).Hash
	b := ComputeFingerprint("java.lang.Error: x\n\tat "+pkg+".A$$ExternalSyntheticLambda7.run(Unknown Source:2)", pkg).Hash
	eq(t, a, b, "hash")
}

func (a *testApp) store(appID string, versionCode int, install string, line int) *StoreResult {
	a.t.Helper()
	app := GetApp(a.db, appID)
	p, err := ParseACRAReport(mustJSON(acraReport(pkg, map[string]any{
		"APP_VERSION_CODE": versionCode, "INSTALLATION_ID": install, "STACK_TRACE": trace(line, ""),
	})), time.Now())
	if err != nil {
		a.t.Fatal(err)
	}
	r, err := StoreReport(a.db, app, p)
	if err != nil {
		a.t.Fatal(err)
	}
	return r
}

func TestReportsGroupIntoOneIssue(t *testing.T) {
	a := newTestApp(t)
	app := a.createAppRow(pkg)
	r1 := a.store(app.id, 10, "u1", 10)
	r2 := a.store(app.id, 11, "u1", 55)
	r3 := a.store(app.id, 11, "u2", 70)
	eq(t, r1.NewIssue, true, "first is new")
	eq(t, r2.NewIssue, false, "second is not new")
	eq(t, r1.IssueID, r3.IssueID, "same issue")
	var events, users int64
	a.db.QueryRow("SELECT event_count, user_count FROM issues").Scan(&events, &users)
	eq(t, events, int64(3), "events")
	eq(t, users, int64(2), "users")
	rows, _ := a.db.Query("SELECT version_code, count FROM issue_versions ORDER BY version_code")
	defer rows.Close()
	var got []string
	for rows.Next() {
		var v, n int64
		rows.Scan(&v, &n)
		got = append(got, fmtInt(int(v))+":"+fmtInt(int(n)))
	}
	eq(t, strings.Join(got, ","), "10:1,11:2", "versions")
}

func TestRegressionOnlyForNewerVersion(t *testing.T) {
	a := newTestApp(t)
	app := a.createAppRow(pkg)
	id := a.store(app.id, 10, "i1", 10).IssueID
	eq(t, SetIssueStatus(a.db, id, "resolved"), nil, "resolve")
	status := func() (s string, reg int, rvc int64) {
		a.db.QueryRow("SELECT status, regressed, coalesce(resolved_version_code, 0) FROM issues WHERE id = ?", id).Scan(&s, &reg, &rvc)
		return
	}
	s, _, rvc := status()
	eq(t, s, "resolved", "status")
	eq(t, rvc, int64(10), "resolved version")

	eq(t, a.store(app.id, 10, "i1", 10).Regressed, false, "same version")
	s, _, _ = status()
	eq(t, s, "resolved", "still resolved")

	eq(t, a.store(app.id, 12, "i1", 10).Regressed, true, "newer version")
	s, reg, _ := status()
	eq(t, s, "open", "reopened")
	eq(t, reg, 1, "regressed flag")
}

func TestIgnoredStaysIgnored(t *testing.T) {
	a := newTestApp(t)
	app := a.createAppRow(pkg)
	id := a.store(app.id, 10, "i1", 10).IssueID
	SetIssueStatus(a.db, id, "ignored")
	a.store(app.id, 99, "i1", 10)
	var s string
	a.db.QueryRow("SELECT status FROM issues").Scan(&s)
	eq(t, s, "ignored", "status")
}

func TestRetentionKeepsIssueSummaries(t *testing.T) {
	a := newTestApp(t)
	app := a.createAppRow(pkg)
	a.store(app.id, 10, "u1", 10)
	a.db.Exec("UPDATE reports SET received_at = received_at - ?", 100*day)
	a.store(app.id, 10, "u2", 10)
	eq(t, RunRetention(a.db, 90), int64(1), "deleted")
	eq(t, a.count("reports"), int64(1), "reports left")
	var events, users int64
	a.db.QueryRow("SELECT event_count, user_count FROM issues").Scan(&events, &users)
	eq(t, events, int64(2), "events")
	eq(t, users, int64(2), "users")
}

// ---- retrace ----------------------------------------------------------------

const testMapping = `# compiler: R8
# pg_map_id: abc
com.example.app.data.Repository -> a.b:
# {"id":"sourceFile","fileName":"Repository.kt"}
    java.lang.String name -> a
    1:4:void load(int):20:23 -> a
    5:5:java.lang.String com.example.app.util.Strings.clean(java.lang.String):7:7 -> a
    5:5:void load(int):30 -> a
    void save() -> b
    void delete() -> c
    void reset() -> c
com.example.app.ui.MainActivity -> com.example.app.ui.MainActivity:
# {"id":"sourceFile","fileName":"MainActivity.kt"}
    1:1:void onCreate(android.os.Bundle):15:15 -> onCreate
com.example.app.util.Strings -> a.c:
# {"id":"sourceFile","fileName":"Strings.kt"}
com.example.app.BadThing -> a.d:
`

const obfTrace = "a.d: something broke\n" +
	"\tat a.b.a(SourceFile:3)\n" +
	"\tat a.b.a(SourceFile:5)\n" +
	"\tat a.b.b(SourceFile)\n" +
	"\tat a.b.c(SourceFile:1)\n" +
	"\tat com.example.app.ui.MainActivity.onCreate(SourceFile:1)\n" +
	"\tat android.app.Activity.performCreate(Activity.java:8595)\n" +
	"Caused by: a.d: inner"

func TestLooksLikeMapping(t *testing.T) {
	eq(t, LooksLikeMapping(testMapping), true, "mapping")
	eq(t, LooksLikeMapping("just some text\nnothing here"), false, "text")
}

func TestRetrace(t *testing.T) {
	out := strings.Split(Retrace(obfTrace, ParseMapping(testMapping)), "\n")
	want := []string{
		"com.example.app.BadThing: something broke",
		"\tat com.example.app.data.Repository.load(Repository.kt:22)", // 20 + (3 - 1)
		"\tat com.example.app.util.Strings.clean(Strings.kt:7)",       // inlined callee first
		"\tat com.example.app.data.Repository.load(Repository.kt:30)",
		"\tat com.example.app.data.Repository.save(Repository.kt)",
	}
	for i, w := range want {
		eq(t, out[i], w, "line "+fmtInt(i))
	}
	if !regexp.MustCompile(`Repository\.delete \| reset`).MatchString(out[5]) {
		t.Fatalf("ambiguous frame should list both candidates: %q", out[5])
	}
	eq(t, out[6], "\tat com.example.app.ui.MainActivity.onCreate(MainActivity.kt:15)", "line 6")
	eq(t, out[7], "\tat android.app.Activity.performCreate(Activity.java:8595)", "untouched")
	eq(t, out[8], "Caused by: com.example.app.BadThing: inner", "caused by")
}

func TestMappingUsedForGroupingAcrossBuilds(t *testing.T) {
	a := newTestApp(t)
	app := a.createAppRow(pkg)
	v10, v11 := "1.0", "1.1"
	eq(t, SaveMapping(a.db, app.id, 10, &v10, testMapping), nil, "save 10")
	m11 := strings.NewReplacer("-> a.b:", "-> z.q:", "-> a.d:", "-> z.r:").Replace(testMapping)
	eq(t, SaveMapping(a.db, app.id, 11, &v11, m11), nil, "save 11")

	ten, ninety := int64(10), int64(99)
	out, ok := Deobfuscate(a.db, app.id, &ten, obfTrace)
	if !ok || !strings.Contains(out, "Repository.load") {
		t.Fatalf("deobfuscate failed: %q", out)
	}
	if _, ok := Deobfuscate(a.db, app.id, &ninety, obfTrace); ok {
		t.Fatal("no mapping for 99")
	}
	row := GetApp(a.db, app.id)
	storeTrace := func(vc int, tr string) *StoreResult {
		p, err := ParseACRAReport(mustJSON(acraReport(pkg, map[string]any{"APP_VERSION_CODE": vc, "STACK_TRACE": tr})), time.Now())
		if err != nil {
			t.Fatal(err)
		}
		r, err := StoreReport(a.db, row, p)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	r10 := storeTrace(10, obfTrace)
	obf11 := strings.NewReplacer("a.b.", "z.q.", "a.d:", "z.r:").Replace(obfTrace)
	r11 := storeTrace(11, obf11)
	eq(t, r10.IssueID, r11.IssueID, "same bug in differently obfuscated builds is one issue")
	var title, stored string
	a.db.QueryRow("SELECT title FROM issues").Scan(&title)
	eq(t, title, "com.example.app.BadThing: inner", "title")
	a.db.QueryRow("SELECT stack_trace FROM reports WHERE version_code = 11").Scan(&stored)
	eq(t, stored, obf11, "original trace kept")
}

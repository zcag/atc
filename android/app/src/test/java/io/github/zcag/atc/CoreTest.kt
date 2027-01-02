package io.github.zcag.atc

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class CoreTest {
    private fun pem(name: String) = Pin.parseAll(javaClass.classLoader!!.getResource(name).readBytes())
    private val issued = pem("chain.pem")[0].notBefore

    @Test fun pinnedRootAcceptsItsChain() = assertTrue(Pin.validates(pem("chain.pem"), pem("root.pem")[0], issued))
    @Test fun pinnedRootRefusesOtherChains() = assertFalse(Pin.validates(pem("chain.pem"), pem("other.pem")[0], issued))
    @Test fun pinnedRootRefusesExpiredLeaf() = assertFalse(Pin.validates(pem("chain.pem"), pem("root.pem")[0], java.util.Date(issued.time + 400L * 86400_000)))
    @Test fun selfSignedLeafCanBeItsOwnAnchor() = assertTrue(Pin.validates(pem("other.pem"), pem("other.pem")[0]))

    @Test fun sentencesInARowAreOneTurn() {
        var log = emptyList<Calls.Turn>()
        for ((you, said) in listOf("hi" to "", "" to "One.", "" to "Two.", "more" to "", "" to "Three.")) log = Calls.logged(log, you, false, said, "Assistant")
        assertEquals(listOf(listOf("hi"), listOf("One.", "Two."), listOf("more"), listOf("Three.")), log.map { it.parts })
        assertEquals(listOf(true, false, true, false), log.map { it.yours })
    }

    @Test fun wordsSaidOnAfterAPauseStandInForTheFirstOnes() {
        var log = Calls.logged(emptyList(), "so", false, "Let me see.", "Assistant")
        log = Calls.logged(log, "so what", true, "", "Assistant")
        assertEquals(listOf(listOf("so what"), listOf("Let me see.")), log.map { it.parts })
        assertEquals(listOf("so what now"), Calls.yours(log, "so what now", true).first().parts)
    }

    @Test fun aMovedLineKeepsTheLogAndStartsItsOwnTurn() {
        val log = Calls.logged(emptyList(), "", false, "Moving you.", "Assistant")
        assertEquals(log, Calls.logged(log, "", false, "", "Tracker"))
        assertEquals(listOf("Assistant", "Tracker"), Calls.logged(log, "", false, "Hello.", "Tracker").map { it.who })
    }

    @Test fun aLongCallKeepsItsLatestTurns() {
        var log = emptyList<Calls.Turn>()
        repeat(300) { log = Calls.extended(log, it % 2 == 0, "x", "$it") }
        assertEquals(200, log.size)
        assertEquals(listOf("299"), log.last().parts)
    }

    @Test fun fingerprint() {
        assertEquals("ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad", sha256("abc".toByteArray()))
        assertEquals("BA:78:16", pretty("ba7816"))
    }

    @Test fun updateApkStaysOnTheServer() {
        fun release(apk: String) = Release(2, "2", apk, "00")
        assertEquals("/app/atc.apk", release("/app/atc.apk").localApk)
        for (bad in listOf("https://evil.example/x.apk", "http://evil.example/x.apk", "//evil.example/x.apk", "/\\\\evil.example/x.apk", "x.apk", "@evil.example/x.apk", ""))
            assertNull(bad, release(bad).localApk)
    }

    @Test fun updateMustBeThisAppFromThisSigner() {
        val mine = setOf("aa")
        assertNull(apkProblem("io.a", mine, "io.a", mine))
        assertTrue(apkProblem("io.a", mine, "io.b", mine)!!.contains("different app"))
        assertTrue(apkProblem("io.a", mine, null, emptySet())!!.contains("unreadable"))
        assertTrue(apkProblem("io.a", mine, "io.a", setOf("bb"))!!.contains("signed"))
        assertTrue(apkProblem("io.a", mine, "io.a", setOf("aa", "bb"))!!.contains("signed"))
        assertTrue(apkProblem("io.a", mine, "io.a", emptySet())!!.contains("signed"))
        assertTrue(apkProblem("io.a", emptySet(), "io.a", emptySet())!!.contains("signed"))
    }

    @Test fun sharedFilesNeedTheShareBase() {
        assertEquals(1, sharedIndex("/__shared/abc/1", "/__shared/abc/"))
        assertNull(sharedIndex("/__shared/1", "/__shared/abc/"))
        assertNull(sharedIndex("/__shared/abd/1", "/__shared/abc/"))
        assertNull(sharedIndex("/__shared/abc/x", "/__shared/abc/"))
        assertNull(sharedIndex("/__shared/abc/1", null))
    }

    @Test fun serverUrls() {
        assertEquals("https://atc.example", serverUrl(" https://atc.example/ "))
        assertEquals("http://box:7272/atc", serverUrl("http://box:7272/atc"))
        assertNull(serverUrl("atc.example"))
        assertNull(serverUrl("ftp://atc.example"))
        assertNull(serverUrl("https://"))
    }

    @Test fun release() {
        val r = Release.parse("""{"versionCode":42,"versionName":"0.42","apk":"/app/atc.apk","sha256":"ABCD"}""")
        assertEquals(42, r.versionCode)
        assertEquals("0.42", r.versionName)
        assertEquals("abcd", r.sha256)
        assertTrue(r.newerThan(41))
        assertFalse(r.newerThan(42))
        assertFalse(r.newerThan(43))
        assertEquals(0L, r.size)
        assertEquals(emptyList<String>(), r.changes(41))
    }

    @Test fun releaseChanges() {
        val r = Release.parse("""{"versionCode":42,"sha256":"ab","size":4200000,"notes":[{"v":42,"text":"Newest"},{"v":41,"text":"Older"},{"v":40,"text":"Had it"},{"v":39,"text":" "}]}""")
        assertEquals(4_200_000L, r.size)
        assertEquals(listOf("Newest", "Older"), r.changes(40))
        assertEquals("4.2 MB", megabytes(r.size))
    }

    @Test fun note() {
        val n = Note.parse("""{"title":"api","body":"done","tag":"s1","url":"/#/s/s1"}""".toByteArray())!!
        assertEquals("api", n.title)
        assertEquals("done", n.body)
        assertEquals("/#/s/s1", n.url)
        assertEquals(n.id, Note.parse("""{"tag":"s1"}""".toByteArray())!!.id)
    }

    @Test fun noteCarriesReplies() {
        val n = Note.parse("""{"tag":"s1","session":"ab12cd34","replies":["ok go"," ","status?"]}""".toByteArray())!!
        assertEquals("ab12cd34", n.session)
        assertEquals(listOf("ok go", "status?"), n.replies)
        val bad = Note.parse("""{"tag":"s1","session":"../usage","replies":["ok go"]}""".toByteArray())!!
        assertEquals("", bad.session)
        assertEquals(emptyList<String>(), bad.replies)
    }

    @Test fun noteKeepsLinksOnTheServer() {
        assertEquals("/", Note.parse("""{"tag":"s","url":"https://evil.example"}""".toByteArray())!!.url)
        assertEquals("/", Note.parse("""{"tag":"s","url":"//evil.example"}""".toByteArray())!!.url)
        assertNull(Note.parse("not json".toByteArray()))
    }

    @Test fun ringIsOnlyTakenWhileFresh() {
        val r = Ring.parse("""{"ring":{"reason":"deploy bitti","at":1000}}""")!!
        assertEquals("deploy bitti", r.reason)
        assertEquals(true, r.fresh(1030))
        assertEquals(false, r.fresh(1100))
        assertNull(Ring.parse("""{"title":"x","body":"y"}"""))
    }

    @Test fun clearNamesItsNotifications() {
        assertEquals(listOf("s1", "s1/note"), cleared("""{"clear":["s1","s1/note"]}"""))
        assertNull(cleared("""{"title":"atc","body":"clear"}"""))
    }

    @Test fun updatesWaitForTheCallAndTheCar() {
        assertTrue(canUpdate(call = false, car = 0))
        assertFalse(canUpdate(call = true, car = 0))
        assertFalse(canUpdate(call = false, car = 2))
        assertFalse(canUpdate(call = false, car = null))
    }
}

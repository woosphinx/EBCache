package com.ebcache.tv

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Test

class UiFormatTest {
    @Test
    fun formatsBytes() {
        assertEquals("0 B", UiFormat.bytes(0))
        assertEquals("512 B", UiFormat.bytes(512))
        assertEquals("64 KiB", UiFormat.bytes(64 * 1024L))
        assertEquals("64.0 MiB", UiFormat.bytes(64L * 1024 * 1024))
        assertEquals("1.50 GiB", UiFormat.bytes(1536L * 1024 * 1024))
    }

    @Test
    fun formatsMbpsAndProtection() {
        assertEquals("40.1 Mbps", UiFormat.mbps(40.123))
        assertEquals("未知（码率未知）", UiFormat.protection(null))
        assertEquals("42 秒", UiFormat.protection(42.4))
        assertEquals("2 分 5 秒", UiFormat.protection(125.0))
        assertEquals("1 小时 2 分", UiFormat.protection(3725.0))
    }

    @Test
    fun validatesUpstreamUrls() {
        assertNull(UiFormat.validateUpstream("http://192.168.1.1:8096"))
        assertNull(UiFormat.validateUpstream("https://emby.example.com/prefix"))
        assertNotNull(UiFormat.validateUpstream(""))
        assertNotNull(UiFormat.validateUpstream("ftp://192.168.1.1"))
        assertNotNull(UiFormat.validateUpstream("http://"))
        assertNotNull(UiFormat.validateUpstream("http://user:pass@192.168.1.1:8096"))
        assertNotNull(UiFormat.validateUpstream("http://192.168.1.1:8096?x=1"))
        assertNotNull(UiFormat.validateUpstream("http://192.168.1.1 :8096"))
    }

    @Test
    fun validatesPortRange() {
        assertEquals(1024, UiFormat.validatePort("1024"))
        assertEquals(18096, UiFormat.validatePort(" 18096 "))
        assertEquals(65535, UiFormat.validatePort("65535"))
        assertNull(UiFormat.validatePort("80"))
        assertNull(UiFormat.validatePort("70000"))
        assertNull(UiFormat.validatePort("abc"))
    }
}
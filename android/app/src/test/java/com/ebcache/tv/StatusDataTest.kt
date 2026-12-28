package com.ebcache.tv

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class StatusDataTest {
    @Test
    fun parsesRunningSnapshotWithUnknownBitrate() {
        val json = """
            {
              "serviceRunning": true,
              "upstreamConnected": true,
              "activeSessions": 1,
              "cacheCapacityBytes": 536870912,
              "cacheUsedBytes": 85144371,
              "contiguousForwardBytes": 67420160,
              "upstreamMbps": 40.1,
              "downstreamMbps": 19.9,
              "estimatedBitrateMbps": null,
              "estimatedProtectionSeconds": null,
              "cacheHitBytes": 111336448,
              "discardedBytes": 0,
              "reconnectCount": 2,
              "cacheState": "upstream_error_using_cache",
              "cacheStateReason": "upstream temporarily unavailable (HTTP 503)",
              "playbackUsingCache": true,
              "mainPlaybackActive": true,
              "upstreamReconnecting": true,
              "authAbnormal": false,
              "mediaAddressInvalid": false,
              "lastError": "upstream temporarily unavailable (HTTP 503)"
            }
        """.trimIndent()
        val s = StatusData.parse(json)
        assertTrue(s.serviceRunning)
        assertTrue(s.upstreamConnected)
        assertEquals(1, s.activeSessions)
        assertEquals(536870912L, s.cacheCapacityBytes)
        assertEquals(85144371L, s.cacheUsedBytes)
        assertEquals(67420160L, s.contiguousForwardBytes)
        assertEquals(40.1, s.upstreamMbps, 0.001)
        assertEquals(19.9, s.downstreamMbps, 0.001)
        assertNull(s.estimatedProtectionSeconds)
        assertEquals(2L, s.reconnectCount)
        assertEquals("upstream_error_using_cache", s.cacheState)
        assertTrue(s.playbackUsingCache)
        assertTrue(s.upstreamReconnecting)
        assertEquals("upstream temporarily unavailable (HTTP 503)", s.lastError)
    }

    @Test
    fun parsesStopSnapshotAndKnownProtection() {
        val s = StatusData.parse(
            """{"serviceRunning":false,"upstreamConnected":false,"estimatedProtectionSeconds":18.5}"""
        )
        assertFalse(s.serviceRunning)
        assertFalse(s.upstreamConnected)
        assertEquals(0L, s.cacheUsedBytes)
        assertEquals(18.5, s.estimatedProtectionSeconds!!, 0.001)
    }

    @Test
    fun invalidJsonFallsBackToStoppedDefaults() {
        val s = StatusData.parse("not-json")
        assertFalse(s.serviceRunning)
        assertEquals(0L, s.cacheCapacityBytes)
        assertNull(s.estimatedProtectionSeconds)
    }
}
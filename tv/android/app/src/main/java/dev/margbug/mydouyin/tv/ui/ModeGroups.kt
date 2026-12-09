package dev.margbug.mydouyin.tv.ui

import dev.margbug.mydouyin.tv.core.Mode

/** Scheme B's 6 top-level mode groups on Android TV, preserving all 10 underlying [Mode] engines. */
enum class ModeGroup(
    val title: String,
    val modes: List<Mode>,
) {
    SHORT_VIDEO("短视频", listOf(Mode.DOUYIN, Mode.TIKTOK)),
    HONGGUO("红果短剧", listOf(Mode.HONGGUO)),
    VIDEO_COMMUNITY("视频社区", listOf(Mode.BILI, Mode.YOUTUBE)),
    VOD_DRAMA("影视剧集", listOf(Mode.RENREN, Mode.TVBOX)),
    LIVE_HUB("聚合直播", listOf(Mode.LIVE)),
    READ_LISTEN("阅读听书", listOf(Mode.FANQIE, Mode.XIMALAYA));

    val isMulti: Boolean get() = modes.size > 1

    /** Returns the alternate mode in this group for [mode], or null for single-mode groups. */
    fun siblingOf(mode: Mode): Mode? = modes.firstOrNull { it != mode }

    companion object {
        private val byMode: Map<Mode, ModeGroup> = buildMap {
            for (group in ModeGroup.entries) {
                for (mode in group.modes) {
                    put(mode, group)
                }
            }
        }

        fun of(mode: Mode): ModeGroup = byMode.getValue(mode)
    }
}

/**
 * Tracks the last-used [Mode] within each [ModeGroup] so returning to a multi-mode group
 * restores the user's preferred sub-mode.
 */
data class ModeGroupMemory(
    private val remembered: Map<ModeGroup, Mode> = emptyMap(),
) {
    fun remember(mode: Mode): ModeGroupMemory {
        val group = ModeGroup.of(mode)
        return if (remembered[group] == mode) this else ModeGroupMemory(remembered + (group to mode))
    }

    /** Returns [currentMode] if it belongs to [group], else the remembered mode for [group], else its first mode. */
    fun primaryMode(group: ModeGroup, currentMode: Mode): Mode = when {
        currentMode in group.modes -> currentMode
        else -> remembered[group]?.takeIf { it in group.modes } ?: group.modes.first()
    }

    fun encode(): String = remembered.entries
        .sortedBy { it.key.ordinal }
        .joinToString(",") { (group, mode) -> "${group.name}=${mode.id}" }

    companion object {
        fun decode(raw: String?): ModeGroupMemory {
            if (raw.isNullOrBlank()) return ModeGroupMemory()
            val parsed = buildMap {
                for (entry in raw.split(',')) {
                    val sep = entry.indexOf('=')
                    if (sep <= 0) continue
                    val group = ModeGroup.entries.firstOrNull { it.name == entry.substring(0, sep) } ?: continue
                    val mode = Mode.fromId(entry.substring(sep + 1)) ?: continue
                    if (mode in group.modes) put(group, mode)
                }
            }
            return ModeGroupMemory(parsed)
        }
    }
}

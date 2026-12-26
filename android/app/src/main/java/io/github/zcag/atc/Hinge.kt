package io.github.zcag.atc

import android.app.Activity
import android.graphics.Rect
import androidx.window.layout.FoldingFeature
import androidx.window.layout.WindowInfoTracker
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.flow.distinctUntilChanged
import kotlinx.coroutines.flow.map
import kotlinx.coroutines.launch
import java.util.Locale

/** The fold crossing this window, in window pixels; null on a phone that has none, or closed. */
data class Hinge(val bounds: Rect, val vertical: Boolean, val half: Boolean) {
    /** What the page's window.atcFold takes: CSS pixels, measured from the page's own corner. */
    fun js(left: Int, top: Int, density: Float) = "{vertical:$vertical,half:$half,x:%.1f,y:%.1f,gap:%.1f}".format(Locale.ROOT,
        (bounds.exactCenterX() - left) / density, (bounds.exactCenterY() - top) / density, (if (vertical) bounds.width() else bounds.height()) / density)

    companion object {
        fun watch(a: Activity, scope: CoroutineScope, on: (Hinge?) -> Unit) = scope.launch {
            WindowInfoTracker.getOrCreate(a).windowLayoutInfo(a)
                .map { info -> info.displayFeatures.filterIsInstance<FoldingFeature>().firstOrNull()?.let {
                    Hinge(it.bounds, it.orientation == FoldingFeature.Orientation.VERTICAL, it.state == FoldingFeature.State.HALF_OPENED)
                } }
                .distinctUntilChanged().collect { on(it) }
        }
    }
}

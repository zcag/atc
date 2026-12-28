package io.github.zcag.atc

import android.content.Context
import android.util.Log
import androidx.car.app.connection.CarConnection
import androidx.lifecycle.LiveData
import androidx.lifecycle.Observer

/** Whether the phone is showing Android Auto on a car's screen. A car connected over Bluetooth alone doesn't count: Android
 *  can't tell it from a speaker. */
object Car {
    @Volatile var connected = false
        private set
    private var type: LiveData<Int>? = null
    private val seen = Observer<Int> {
        connected = it == CarConnection.CONNECTION_TYPE_PROJECTION
        Log.i("atc", "car: ${if (connected) "Android Auto is on" else "none"} ($it)")
    }

    fun watch(c: Context) {
        unwatch()
        type = CarConnection(c.applicationContext).type.also { it.observeForever(seen) }
    }

    fun unwatch() {
        type?.removeObserver(seen)
        type = null
        connected = false
    }
}

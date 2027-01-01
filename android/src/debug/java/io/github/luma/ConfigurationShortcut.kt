package io.github.luma

import android.content.Intent

internal fun opensConfiguration(intent: Intent): Boolean = intent.getBooleanExtra("lumaConfigure", false)

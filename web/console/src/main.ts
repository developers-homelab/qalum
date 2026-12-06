import { createApp } from 'vue'
import App from './App.vue'
import { router } from './router'
import { locale } from './i18n'
import { startDaylight } from './daylight'
import { startAppearance } from './appearance'
import { startLocation } from './location'
import './styles/index.css'

document.documentElement.lang = locale.value

// Before mount, so the first paint already has the right sky rather than
// crossfading into it a frame later.
const stopAppearance = startAppearance()
const stopLocation = startLocation()
const stopDaylight = startDaylight()

if (import.meta.hot) {
  import.meta.hot.dispose(() => {
    stopAppearance()
    stopLocation()
    stopDaylight()
  })
}

createApp(App).use(router).mount('#app')

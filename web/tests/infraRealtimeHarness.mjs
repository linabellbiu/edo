import * as vue from 'vue'
import {loadFrontend} from './acceptanceHarness.mjs'

export function infrastructureEvents() {
  const subscribers = new Set(), document = new EventTarget()
  const module = loadFrontend('../src/composables/useInfrastructureEvents.ts', {
    vue, '@/utils/deliveryEvents': {
      subscribeDeliveryEvents(subscriber) {
        subscribers.add(subscriber)
        subscriber.initial()
        return () => subscribers.delete(subscriber)
      },
    },
  }, {document})
  return {
    modules: {'@/composables/useInfrastructureEvents': module},
    document, subscribers,
    broad(resource) { subscribers.forEach(entry => entry.event({type: 'changed', resources: [resource]})) },
    change(resource, id) { subscribers.forEach(entry => entry.event({type: 'changed', resources: [resource], changes: [{resource,id}]})) },
    reconnect() { subscribers.forEach(entry => entry.event({type: 'resync'})) },
    visible(visible) {
      document.hidden = !visible
      document.dispatchEvent(new Event('visibilitychange'))
      if (visible) subscribers.forEach(entry => entry.event({type: 'resync'}))
    },
  }
}

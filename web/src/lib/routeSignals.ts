import { getContext, setContext } from 'svelte';

export interface RouteSignals {
  reportTitle: (entityKey: string, name: string) => void;
  reportReady: () => void;
}

const ROUTE_SIGNALS_KEY = Symbol('vvRouteSignals');

export function setRouteSignals(signals: RouteSignals): void {
  setContext(ROUTE_SIGNALS_KEY, signals);
}

export function getRouteSignals(): RouteSignals | undefined {
  return getContext<RouteSignals | undefined>(ROUTE_SIGNALS_KEY);
}

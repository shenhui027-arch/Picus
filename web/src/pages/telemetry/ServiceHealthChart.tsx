import { useMemo } from 'react';
import { useTranslation } from 'react-i18next';
import {
  HierarchyTreemapChart, InteractiveChartFrame, Panel, QuadrantScatterChart, Segmented,
  type BubblePoint, type HierarchyNode,
} from '../../ui';

export type ServiceChartView = 'scatter' | 'treemap';

interface ServiceHealthChartProps {
  scatterPoints: BubblePoint[];
  namespaceNodes: HierarchyNode[];
  chartView: ServiceChartView;
  onViewChange: (view: ServiceChartView) => void;
  onService: (key: string) => void;
  onNamespace: (namespace: string) => void;
}

export function ServiceHealthChart({
  scatterPoints, namespaceNodes, chartView, onViewChange, onService, onNamespace,
}: ServiceHealthChartProps) {
  const { t } = useTranslation('telemetry');
  const scatterLogX = useMemo(() => {
    if (scatterPoints.length < 2) return false;
    const xs = scatterPoints.map(p => p.x);
    const minX = Math.min(...xs);
    const maxX = Math.max(...xs);
    return minX > 0 && maxX / minX >= 20;
  }, [scatterPoints]);
  if (!scatterPoints.length && !namespaceNodes.length) return null;

  return (
    <Panel className="px-4 py-3">
      <InteractiveChartFrame
        collapsible
        defaultCollapsed={scatterPoints.length < 3 && (chartView === 'scatter' || namespaceNodes.length === 0)}
        showTableToggle={false}
        title={chartView === 'scatter' && scatterPoints.length > 0 ? t('services.stats.scatterTitle') : t('services.stats.namespaceHealth')}
        extra={scatterPoints.length > 0 && namespaceNodes.length > 0 ? (
          <Segmented<ServiceChartView>
            size="xs"
            label={t('services.stats.scatterTitle')}
            value={chartView}
            onChange={onViewChange}
            options={[
              { value: 'scatter', label: t('services.stats.scatterTitle') },
              { value: 'treemap', label: t('services.stats.namespaceHealth') },
            ]}
          />
        ) : undefined}
      >
        {chartView === 'treemap' || scatterPoints.length === 0 ? (
          <HierarchyTreemapChart
            sourceKey="services-page-namespace-health"
            ariaLabel={t('services.stats.namespaceHealth')}
            nodes={namespaceNodes}
            height={230}
            onNodeClick={key => {
              if (key.startsWith('ns:')) {
                const ns = key.slice(3);
                onNamespace(ns === t('common.all') ? '' : ns);
                return;
              }
              onService(key);
            }}
          />
        ) : (
          <QuadrantScatterChart
            sourceKey="services-page-scatter"
            ariaLabel={t('services.stats.scatterTitle')}
            points={scatterPoints}
            xName={t('services.stats.scatterP99')}
            yName={t('services.stats.scatterError')}
            xThreshold={500}
            yThreshold={1}
            xThresholdLabel="500ms"
            yThresholdLabel="1%"
            quadrantLabels={{
              topLeft: t('services.stats.quadrant.topLeft'),
              topRight: t('services.stats.quadrant.topRight'),
              bottomLeft: t('services.stats.quadrant.bottomLeft'),
              bottomRight: t('services.stats.quadrant.bottomRight'),
            }}
            quadrantTones={{
              topLeft: 'warn',
              topRight: 'bad',
              bottomLeft: 'ok',
              bottomRight: 'warn',
            }}
            xLog={scatterLogX}
            height={230}
            onPointClick={onService}
          />
        )}
      </InteractiveChartFrame>
    </Panel>
  );
}
